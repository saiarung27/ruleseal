package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/term"
)

// console is the real terminal. Approval always talks to it directly, never to
// pipes, so output an agent redirects cannot hide what is being approved.
type console struct {
	in, out *os.File
	script  []string // only in the demo: what its made-up person types
}

// stage is the console of the demo's made-up person. Only demo.go sets it.
var stage *console

func (c *console) next() (string, error) {
	if len(c.script) == 0 {
		return "", errors.New("the demo has no answer left")
	}
	a := c.script[0]
	c.script = c.script[1:]
	return a, nil
}

func openConsole() (*console, error) {
	if stage != nil {
		return stage, nil
	}
	no := errors.New("approving needs a person at a terminal")
	if runtime.GOOS == "windows" {
		// Apps give their agents a hidden console. Opening it works, but nobody
		// could ever answer there. A person's console is also connected to us.
		if !slices.ContainsFunc([]*os.File{os.Stdin, os.Stdout, os.Stderr}, func(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }) {
			return nil, no
		}
		in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
		if err != nil {
			return nil, no
		}
		return &console{in: in, out: out}, nil
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, no
	}
	return &console{in: f, out: f}, nil
}

// secret reads a passphrase without showing it. Typing is hidden before the
// prompt appears, because a password manager can paste the moment it does.
func (c *console) secret(prompt string) ([]byte, error) {
	if c.in == nil {
		a, err := c.next()
		fmt.Fprintln(c.out, prompt+strings.Repeat("*", 12))
		return []byte(a), err
	}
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
	if c.in == nil {
		a, err := c.next()
		fmt.Fprintln(c.out, prompt+a)
		return a, err
	}
	fmt.Fprint(c.out, prompt)
	s, err := bufio.NewReader(c.in).ReadString('\n')
	return strings.TrimSpace(s), err
}
