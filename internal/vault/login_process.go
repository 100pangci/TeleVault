package vault

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
)

// loginProcess is the private handle to one tdl child. It deliberately has no
// accessor for the raw terminal or session storage.
type loginProcess interface {
	Output() io.Reader
	Input() io.Writer
	Wait() error
	Interrupt() error
	Kill() error
	Close() error
}

type loginStarter func(context.Context, Config, LoginMode) (loginProcess, error)

// loginCommand mirrors Config.command for the login subcommand. It is built
// without exec.CommandContext because the manager owns cancellation and
// cleanup of the PTY.
func (c Config) loginCommand(mode LoginMode) *exec.Cmd {
	args := []string{
		"--ns", c.Namespace,
		"--storage", "type=bolt,path=" + filepath.Join(c.Data, "session"),
		"--proxy", c.Socks,
		"--limit", strconv.Itoa(max(1, c.Limit)),
		"--threads", strconv.Itoa(max(1, c.Threads)),
		"--disable-progress-ps",
		"login", "-T", string(mode),
	}
	cmd := exec.Command(c.TDL, args...)
	c.childEnv(cmd)
	cmd.Dir = c.Data
	return cmd
}

func pump(r io.Reader, p *loginParser) error {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			p.feed(buf[:n])
		}
		if err != nil {
			return err
		}
	}
}
