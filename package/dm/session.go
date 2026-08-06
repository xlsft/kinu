package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// StartSession runs the session command as the user: a new session
// with the user's credentials, home directory and login environment.
// It blocks until the session command exits.
func (u *User) StartSession(args []string) error {
	if len(args) == 0 {
		args = []string{u.Shell}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = u.Home
	cmd.Env = u.environ()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
		// Make the dm's tty the session's controlling terminal so
		// login shells get working job control.
		Setctty:    true,
		Ctty:       0,
		Foreground: true,
		Credential: &syscall.Credential{
			Uid:    u.UID,
			Gid:    u.GID,
			Groups: u.Groups,
		},
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("dm: session: %w", err)
	}
	return nil
}

// environ builds the login environment for the user's session.
func (u *User) environ() []string {
	env := []string{
		"HOME=" + u.Home,
		"USER=" + u.Name,
		"LOGNAME=" + u.Name,
		"SHELL=" + u.Shell,
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"XDG_SESSION_TYPE=wayland",
		"XDG_SESSION_CLASS=user",
	}
	if term := os.Getenv("TERM"); term != "" {
		env = append(env, "TERM="+term)
	}
	// XDG_RUNTIME_DIR is only exported when it already exists (e.g.
	// created by logind); the dm does not manage it itself.
	rt := fmt.Sprintf("/run/user/%d", u.UID)
	if st, err := os.Stat(rt); err == nil && st.IsDir() {
		env = append(env, "XDG_RUNTIME_DIR="+rt)
	}
	return env
}
