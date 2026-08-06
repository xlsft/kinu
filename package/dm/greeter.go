package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// greeter reads login credentials from a terminal.
type greeter struct {
	in  *os.File
	out *os.File
	r   *bufio.Reader
}

func newGreeter(in, out *os.File) *greeter {
	return &greeter{in: in, out: out, r: bufio.NewReader(in)}
}

// prompt reads one line of input with normal terminal echo.
func (g *greeter) prompt(label string) (string, error) {
	return g.readLine(label, false)
}

// promptSecret reads one line of input with terminal echo disabled.
func (g *greeter) promptSecret(label string) (string, error) {
	return g.readLine(label, true)
}

func (g *greeter) readLine(label string, secret bool) (string, error) {
	fmt.Fprint(g.out, label)
	if secret {
		defer fmt.Fprintln(g.out)
		if restore, err := echoOff(g.in); err == nil {
			defer restore()
		}
	}
	line, err := g.r.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// echoOff disables terminal echo on f and returns a function that
// restores the previous terminal attributes.
func echoOff(f *os.File) (func(), error) {
	fd := int(f.Fd())
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	noecho := *term
	noecho.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &noecho); err != nil {
		return nil, err
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, term) }, nil
}
