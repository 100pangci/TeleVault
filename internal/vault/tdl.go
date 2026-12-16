package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const supported = "0.20.4-televault.3"

func (c Config) Version(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.TDL, "version")
	c.childEnv(cmd)
	b, e := cmd.Output()
	if e != nil {
		return "", errors.New("tdl version command failed")
	}
	v := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	if v != "Version: "+supported {
		return "", errors.New("unsupported tdl version, expected " + supported)
	}
	return supported, nil
}

// Do not inherit host TDL_* flags, API credentials or an unrelated account home.
func (c Config) childEnv(cmd *exec.Cmd) {
	if runtime.GOOS == "linux" {
		cmd.Env = []string{"HOME=" + c.Data, "TMPDIR=" + c.Data, "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	}
}
func (c Config) command(ctx context.Context, args ...string) *exec.Cmd {
	flags := []string{"--ns", c.Namespace, "--storage", "type=bolt,path=" + filepath.Join(c.Data, "session"), "--proxy", c.Socks, "--limit", strconv.Itoa(c.Limit), "--threads", strconv.Itoa(c.Threads), "--disable-progress-ps"}
	cmd := exec.CommandContext(ctx, c.TDL, append(flags, args...)...)
	c.childEnv(cmd)
	cmd.Dir = c.Data
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	return cmd
}
func (c Config) Login(ctx context.Context, mode string) error {
	if mode != "qr" && mode != "code" {
		return invalid
	}
	cmd := c.command(ctx, "login", "-T", mode)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

type exported struct {
	ID       int64     `json:"id"`
	Messages []message `json:"messages"`
}
type message struct {
	ID   int    `json:"id"`
	File string `json:"file"`
	Date int    `json:"date"`
	Text string `json:"text"`
	Raw  *struct {
		Out, Noforwards bool
		GroupedID       int64
		Media           struct {
			Document struct{ Size int64 }
			Photo    json.RawMessage
		}
	} `json:"raw"`
}
type item struct {
	ID   int    `json:"id"`
	File string `json:"file"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}
type plan struct {
	ID       int64  `json:"id"`
	Messages []item `json:"messages"`
}

func (s Source) matchForward(botID int64, m message) bool {
	f := s.Forward
	if f == nil || botID != f.BotID || !m.Raw.Out || m.Date != f.Date || m.Text != f.Caption {
		return false
	}
	if f.Photo {
		return len(m.Raw.Media.Photo) > 0 && string(m.Raw.Media.Photo) != "null"
	}
	size := m.Raw.Media.Document.Size
	if size <= 0 {
		return false
	}
	// Bot API metadata for large files is optional. Match every field that is
	// available and require the unique match enforced by selectMedia.
	if f.Size > 0 && size != f.Size {
		return false
	}
	if f.Name != "" && m.File != f.Name {
		return false
	}
	if f.Size <= 0 && f.Name == "" {
		return false
	}
	return true
}

func (s Source) selectMedia(x exported) (plan, error) {
	p := plan{ID: x.ID}
	if x.ID == 0 || len(x.Messages) > 10000 {
		return p, invalid
	}
	var group int64
	if s.Album {
		for _, m := range x.Messages {
			if m.ID == s.First && m.Raw != nil {
				group = m.Raw.GroupedID
			}
		}
		if group == 0 {
			return p, invalid
		}
	}
	for _, m := range x.Messages {
		if m.Raw == nil || m.Raw.Noforwards || m.ID < 1 {
			continue
		}
		// A photo forward may not expose a file name in the export.
		if m.File == "" && !(s.Forward != nil && s.Forward.Photo) {
			continue
		}
		if s.Album && group != m.Raw.GroupedID {
			continue
		}
		if !s.Album && s.Mode == "id" && (m.ID < s.First || m.ID > s.Last) {
			continue
		}
		if s.Extensions != "" && !slices.Contains(strings.Split(s.Extensions, ","), strings.TrimPrefix(strings.ToLower(filepath.Ext(m.File)), ".")) {
			continue
		}
		size := m.Raw.Media.Document.Size
		if s.Forward != nil && !s.matchForward(x.ID, m) {
			continue
		}
		p.Messages = append(p.Messages, item{m.ID, m.File, "message", size})
	}
	if len(p.Messages) == 0 || s.Forward != nil && len(p.Messages) != 1 {
		return p, invalid
	}
	return p, nil
}
func (c Config) resolve(ctx context.Context, j job) (plan, error) {
	var p plan
	path := filepath.Join(c.Data, j.ID+".json")
	if b, e := os.ReadFile(path); e == nil {
		e = json.Unmarshal(b, &p)
		return p, e
	} else if !os.IsNotExist(e) {
		return p, e
	}
	raw := path + ".raw"
	defer os.Remove(raw)
	if e := c.command(ctx, j.Source.exportArgs(raw)...).Run(); e != nil {
		return p, e
	}
	f, e := os.Open(raw)
	if e != nil {
		return p, e
	}
	defer f.Close()
	var x exported
	if e = json.NewDecoder(io.LimitReader(f, 128<<20)).Decode(&x); e != nil {
		return p, e
	}
	p, e = j.Source.selectMedia(x)
	if e != nil {
		return p, e
	}
	b, e := json.Marshal(p)
	if e != nil {
		return p, e
	}
	if e = os.WriteFile(path+".new", b, 0600); e != nil {
		return p, e
	}
	return p, os.Rename(path+".new", path)
}
func (c Config) download(ctx context.Context, j job, p plan) error {
	dir := filepath.Join(c.Stage, j.ID)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return invalid
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, d := range entries {
		if !d.Type().IsRegular() {
			return invalid
		}
	}
	args := []string{"dl", "--restart", "--skip-same", "-d", dir, "--template", "{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}"}
	if j.Source.Forward != nil {
		args = append(args, "-u", fmt.Sprintf("https://t.me/%s/%d", j.Source.Peer, p.Messages[0].ID))
	} else {
		args = append(args, "-f", filepath.Join(c.Data, j.ID+".json"))
	}
	return c.command(ctx, args...).Run()
}

var outputName = regexp.MustCompile(`^([0-9]+)_([0-9]+)_(.+)$`)

func validateFiles(dir string, p plan) ([]string, error) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	expected := map[int]int64{}
	for _, m := range p.Messages {
		expected[m.ID] = m.Size
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		m := outputName.FindStringSubmatch(name)
		if m == nil || !entry.Type().IsRegular() || strings.HasSuffix(name, ".tmp") || m[1] != strconv.FormatInt(p.ID, 10) {
			return nil, invalid
		}
		id, _ := strconv.Atoi(m[2])
		size, ok := expected[id]
		info, e := entry.Info()
		if e != nil || !ok || info.Size() == 0 || size > 0 && size != info.Size() {
			return nil, invalid
		}
		delete(expected, id)
		files = append(files, name)
	}
	if len(expected) != 0 || len(files) == 0 {
		return nil, errors.New("incomplete tdl output")
	}
	return files, nil
}
