//go:build linux

package vault

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// ptyLogin owns one tdl child attached to a private pseudo-terminal. The
// master side is never exposed outside this package.
type ptyLogin struct {
	cmd    *exec.Cmd
	master *os.File
	done   chan error
	once   sync.Once
}

func startLoginProcess(_ context.Context, cfg Config, mode LoginMode) (loginProcess, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		master.Close()
		return nil, err
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		master.Close()
		return nil, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, err
	}
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: loginRows, Col: loginCols}); err != nil {
		slave.Close()
		master.Close()
		return nil, err
	}

	cmd := cfg.loginCommand(mode)
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:    true,
		Setctty:   true,
		Ctty:      0,
		Pdeathsig: syscall.SIGKILL,
	}
	if err := cmd.Start(); err != nil {
		slave.Close()
		master.Close()
		return nil, err
	}
	slave.Close()

	p := &ptyLogin{cmd: cmd, master: master, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	return p, nil
}

func (p *ptyLogin) Output() io.Reader { return p.master }
func (p *ptyLogin) Input() io.Writer  { return p.master }

func (p *ptyLogin) Wait() error { return <-p.done }

func (p *ptyLogin) Interrupt() error {
	if p.cmd.Process == nil {
		return nil
	}
	err := unix.Kill(-p.cmd.Process.Pid, unix.SIGINT)
	if err == unix.ESRCH {
		return nil
	}
	return err
}

func (p *ptyLogin) Kill() error {
	if p.cmd.Process != nil {
		err := unix.Kill(-p.cmd.Process.Pid, unix.SIGKILL)
		if err != nil && err != unix.ESRCH {
			_ = p.cmd.Process.Kill()
		}
	}
	return p.Close()
}

func (p *ptyLogin) Close() error {
	var err error
	p.once.Do(func() { err = p.master.Close() })
	return err
}
