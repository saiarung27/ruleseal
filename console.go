package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// console is the real terminal. Approval always talks to it directly, never to
// pipes, so output an agent redirects cannot hide what is being approved.
type console struct{ in, out *os.File }

func openConsole() (*console, error) {
	no := errors.New("approving needs a person at a terminal")
	if runtime.GOOS == "windows" {
		in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		return &console{in, out}, nil
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, no
	}
	return &console{f, f}, nil
}

// secret reads a passphrase without showing it. Typing is hidden before the
// prompt appears, because a password manager can paste the moment it does.
func (c *console) secret(prompt string) ([]byte, error) {
	fd := int(c.in.Fd())
	before, err := term.GetState(fd)
	if err != nil {
		return nil, errors.New("cannot hide your passphrase on this terminal, so I will not ask for it")
	}
	// Ctrl+C must not leave the person with a terminal that hides their typing.
	stop, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer func() { signal.Stop(stop); close(done) }()
	go func() {
		select {
		case <-stop:
			_ = term.Restore(fd, before)
			fmt.Fprintln(c.out, "\nStopped. Nothing was approved or changed.")
			os.Exit(130)
		case <-done:
		}
	}()
	if err := hideTyping(fd); err != nil {
		return nil, errors.New("cannot hide your passphrase on this terminal, so I will not ask for it")
	}
	fmt.Fprint(c.out, prompt)
	b, err := term.ReadPassword(fd)
	if e := term.Restore(fd, before); err == nil {
		err = e
	}
	fmt.Fprintln(c.out)
	return b, err
}

func (c *console) line(prompt string) (string, error) {
	fmt.Fprint(c.out, prompt)
	s, err := bufio.NewReader(c.in).ReadString('\n')
	return strings.TrimSpace(s), err
}
