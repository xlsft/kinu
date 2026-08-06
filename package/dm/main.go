package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// System account database locations.
const (
	passwdPath = "/etc/passwd"
	shadowPath = "/etc/shadow"
	groupPath  = "/etc/group"
)

func main() {
	session := flag.String("session", "", "command to run as the session instead of the user's login shell")
	flag.Parse()

	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "dm: warning: not root; authentication and setuid will fail")
	}

	// The greeter must not be interruptible from the keyboard; caught
	// signals reset to their defaults in the session child on exec.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU)
	go func() {
		for range sig {
		}
	}()

	g := newGreeter(os.Stdin, os.Stdout)
	for {
		if err := login(g, *session); err != nil {
			// The tty went away (EOF or read error); nothing left
			// to greet on.
			return
		}
	}
}

// login runs one greet, authenticate and session cycle. An error is
// returned only when the terminal itself fails.
func login(g *greeter, session string) error {
	name, err := g.prompt("kinu login: ")
	if err != nil {
		return err
	}
	password, err := g.promptSecret("Password: ")
	if err != nil {
		return err
	}

	u, uerr := LookupUser(passwdPath, groupPath, name)
	verr := VerifyPassword(shadowPath, name, password)
	if uerr != nil || verr != nil {
		fmt.Fprintln(g.out, "Login incorrect")
		time.Sleep(2 * time.Second)
		return nil
	}

	var args []string
	if session != "" {
		args = strings.Fields(session)
	}
	if err := u.StartSession(args); err != nil {
		fmt.Fprintln(g.out, "dm:", err)
	}

	// The session was the foreground process group; take the
	// terminal back before prompting again.
	reclaimForeground(g.in)
	return nil
}

// reclaimForeground makes the dm's own process group the foreground
// group of its controlling terminal again.
func reclaimForeground(f *os.File) {
	fd := int(f.Fd())
	pgrp := syscall.Getpgrp()
	_ = unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pgrp)
}
