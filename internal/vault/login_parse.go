package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	loginTailLimit = 8192
	loginLineLimit = 4096
	loginRows      = 64
	loginCols      = 256
)

var loginSuccess = regexp.MustCompile(`Login successfully! ID: ([0-9]{1,19}), Username: ([^\r\n]*)`)

var loginPrompts = []struct {
	prompt LoginPrompt
	label  string
}{
	{PromptPhone, "Enter your phone number:"},
	{PromptCode, "Enter Code:"},
	{PromptPassword, "Enter 2FA Password:"},
}

type ansiMode uint8

const (
	ansiText ansiMode = iota
	ansiEsc
	ansiCSI
	ansiOSC
	ansiOSCEsc
)

// loginParser strips terminal control sequences, answers survey prompts and
// extracts QR codes. It never forwards raw terminal data to the caller.
type loginParser struct {
	ctx    context.Context
	opts   LoginOptions
	phone  string
	input  io.Writer
	cancel context.CancelCauseFunc

	mode    ansiMode
	csi     []byte
	bottom  bool
	line    []byte
	tail    []byte
	qrLines []string
	lastQR  string
	qrIndex int

	answered map[LoginPrompt]bool
	acct     Account
	failed   bool
}

func newLoginParser(ctx context.Context, opts LoginOptions, phone string, input io.Writer, cancel context.CancelCauseFunc) *loginParser {
	return &loginParser{
		ctx:      ctx,
		opts:     opts,
		phone:    phone,
		input:    input,
		cancel:   cancel,
		answered: make(map[LoginPrompt]bool),
	}
}

func (p *loginParser) feed(data []byte) {
	for _, b := range data {
		switch p.mode {
		case ansiText:
			if b == 0x1b {
				p.mode = ansiEsc
				continue
			}
			p.visible(b)
		case ansiEsc:
			switch b {
			case '[':
				p.mode = ansiCSI
				p.csi = p.csi[:0]
			case ']':
				p.mode = ansiOSC
			case 0x1b:
				// stay in escape state
			default:
				p.mode = ansiText
			}
		case ansiCSI:
			if b >= 0x40 && b <= 0x7e {
				p.csiFinal(b)
				p.mode = ansiText
				continue
			}
			if len(p.csi) < 32 {
				p.csi = append(p.csi, b)
			}
		case ansiOSC:
			switch b {
			case 0x07:
				p.mode = ansiText
			case 0x1b:
				p.mode = ansiOSCEsc
			}
		case ansiOSCEsc:
			switch b {
			case '\\':
				p.mode = ansiText
			case 0x1b:
				// stay
			default:
				p.mode = ansiOSC
			}
		}
	}
	p.scan()
}

func (p *loginParser) csiFinal(final byte) {
	switch final {
	case 'A':
		p.boundary()
	case 'H', 'f':
		if string(p.csi) == "999;999" {
			p.bottom = true
		}
	case 'n':
		if string(p.csi) == "6" {
			p.dsr()
		}
	}
}

// dsr answers the terminal cursor position report survey asks for. Without it
// survey blocks before reading the phone/code/password.
func (p *loginParser) dsr() {
	if p.input == nil || p.failed {
		return
	}
	response := "\x1b[1;1R"
	if p.bottom {
		response = fmt.Sprintf("\x1b[%d;%dR", loginRows, loginCols)
		p.bottom = false
	}
	if _, err := io.WriteString(p.input, response); err != nil {
		p.fail(fmt.Errorf("%w: %v", ErrLoginFailed, err))
	}
}

func (p *loginParser) visible(b byte) {
	if b == '\n' {
		line := strings.TrimSuffix(string(p.line), "\r")
		p.line = p.line[:0]
		p.lineText(line)
		p.appendTail(b)
		return
	}
	if len(p.line) < loginLineLimit {
		p.line = append(p.line, b)
	}
	p.appendTail(b)
}

func (p *loginParser) appendTail(b byte) {
	p.tail = append(p.tail, b)
	if len(p.tail) > 2*loginTailLimit {
		copy(p.tail, p.tail[len(p.tail)-loginTailLimit:])
		p.tail = p.tail[:loginTailLimit]
	}
}

func (p *loginParser) boundary() {
	if len(p.line) > 0 {
		line := strings.TrimSuffix(string(p.line), "\r")
		p.line = p.line[:0]
		p.lineText(line)
	}
	p.flushQR()
}

func (p *loginParser) lineText(line string) {
	if p.isQRLine(line) {
		// A terminal row is not a frame. Keep the candidate bounded even
		// if the child produces a long run of non-QR block characters.
		if len(p.qrLines) >= (maxQRWidth+1)/2 ||
			(len(p.qrLines) > 0 && utf8.RuneCountInString(p.qrLines[0]) != utf8.RuneCountInString(line)) {
			p.flushQR()
		}
		p.qrLines = append(p.qrLines, line)
		return
	}
	p.flushQR()
}

func (p *loginParser) isQRLine(line string) bool {
	n := 0
	for _, r := range line {
		switch r {
		case ' ', '█', '▄', '▀':
		default:
			return false
		}
		n++
		if n > maxQRWidth {
			return false
		}
	}
	return n >= minQRWidth
}

func (p *loginParser) flushQR() {
	lines := p.qrLines
	p.qrLines = nil
	if len(lines) == 0 || p.failed || p.opts.Mode != LoginModeQR {
		return
	}
	width := utf8.RuneCountInString(lines[0])
	if width < minQRWidth || width > maxQRWidth || len(lines) != (width+1)/2 {
		return
	}
	for _, line := range lines {
		if utf8.RuneCountInString(line) != width {
			return
		}
	}
	key := strings.Join(lines, "\n")
	if key == p.lastQR {
		return
	}
	png, err := renderQR(lines)
	if err != nil {
		if errors.Is(err, errInvalidQR) {
			return // unrelated/incomplete terminal output is not a QR frame
		}
		p.fail(err)
		return
	}
	p.lastQR = key
	code := QRCode{PNG: png, Size: width, Index: p.qrIndex}
	p.qrIndex++
	if err := p.qr(code); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLoginTimeout) {
			p.fail(err)
		} else {
			p.fail(ErrQRFailed)
		}
	}
}

func (p *loginParser) scan() {
	if p.failed {
		return
	}
	s := string(p.tail)
	if m := loginSuccess.FindStringSubmatch(s); m != nil {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 {
			p.acct = Account{ID: id, Username: cleanUsername(m[2])}
		}
		return
	}
	for _, entry := range loginPrompts {
		if p.answered[entry.prompt] || !strings.Contains(s, entry.label) {
			continue
		}
		p.answer(entry.prompt)
		if p.failed {
			return
		}
	}
}

func (p *loginParser) answer(prompt LoginPrompt) {
	p.answered[prompt] = true
	value := ""
	if prompt == PromptPhone && p.phone != "" {
		value = p.phone
	} else {
		var err error
		value, err = p.ask(prompt)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLoginTimeout) {
				p.fail(err)
			} else if errors.Is(err, ErrInputRequired) {
				p.fail(ErrInputRequired)
			} else {
				p.fail(ErrInputFailed)
			}
			return
		}
	}
	value, err := cleanLoginInput(prompt, value)
	if err != nil {
		p.fail(err)
		return
	}
	if p.input == nil {
		p.fail(ErrInputRequired)
		return
	}
	if _, err := io.WriteString(p.input, value+"\n"); err != nil {
		p.fail(fmt.Errorf("%w: %v", ErrLoginFailed, err))
	}
}

type loginAnswer struct {
	value string
	err   error
}

func (p *loginParser) ask(prompt LoginPrompt) (string, error) {
	if p.opts.Input == nil {
		return "", ErrInputRequired
	}
	ch := make(chan loginAnswer, 1)
	go func() {
		value, err := p.opts.Input(p.ctx, prompt)
		ch <- loginAnswer{value, err}
	}()
	select {
	case a := <-ch:
		return a.value, a.err
	case <-p.ctx.Done():
		if cause := context.Cause(p.ctx); cause != nil {
			return "", cause
		}
		return "", p.ctx.Err()
	}
}

func (p *loginParser) qr(code QRCode) error {
	if p.opts.QR == nil {
		return ErrQRRequired
	}
	ch := make(chan error, 1)
	go func() { ch <- p.opts.QR(p.ctx, code) }()
	select {
	case err := <-ch:
		return err
	case <-p.ctx.Done():
		if cause := context.Cause(p.ctx); cause != nil {
			return cause
		}
		return p.ctx.Err()
	}
}

func (p *loginParser) fail(err error) {
	if err == nil {
		err = ErrLoginFailed
	}
	if p.failed {
		return
	}
	p.failed = true
	p.cancel(err)
}

func (p *loginParser) account() Account {
	return p.acct
}

var (
	loginPhone = regexp.MustCompile(`^\+?[0-9][0-9 ()\-]{4,31}$`)
	loginCode  = regexp.MustCompile(`^[0-9]{3,12}$`)
)

func cleanLoginInput(prompt LoginPrompt, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > 256 {
		return "", ErrInvalidInput
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", ErrInvalidInput
		}
	}
	switch prompt {
	case PromptPhone:
		if len(v) > 32 || !loginPhone.MatchString(v) {
			return "", ErrInvalidInput
		}
		digits := 0
		for _, r := range v {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if digits < 5 || digits > 15 {
			return "", ErrInvalidInput
		}
	case PromptCode:
		if !loginCode.MatchString(v) {
			return "", ErrInvalidInput
		}
	case PromptPassword:
		if utf8.RuneCountInString(v) > 256 {
			return "", ErrInvalidInput
		}
	default:
		return "", ErrInvalidInput
	}
	return v, nil
}
