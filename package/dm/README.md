# dm

A minimal display manager in pure Go: a tty greeter that authenticates
the user against the system shadow database and starts their session
(by default — a login shell, for example one running the `kinu`
compositor).

## Build

```
go build -o dm .
```

Only Go module dependencies (`x/sys`); no cgo required.

## Run

Root is required (to read `/etc/shadow` and setuid into the session).
Usually started on a free console from inittab or manually:

```
sudo ./dm
sudo ./dm -session "kinu-compositor"
```

The `-session` flag sets the session command instead of the user's login
shell.

Work cycle: prompt for login and password → verify → start the session
as the user → after the session exits, back to the greeter. On tty
hangup (EOF) dm exits.

## Authentication

The password is verified against `/etc/shadow`: yescrypt (`$y$`, the
default in modern distributions), sha512-crypt (`$6$`) and sha256-crypt
(`$5$`) are implemented, without PAM or cgo. yescrypt is a pure Go port
of the reference implementation (`yescrypt.go`), verified against the
system libxcrypt. Locked (`!`, `*`) and passwordless entries never let
anyone in.

## Session

The session starts in a new kernel session (`setsid`) with a controlling
tty and the user's privileges (uid, gid, supplementary groups from
`/etc/group`), with the home directory as the working directory.
Environment: `HOME`, `USER`, `LOGNAME`, `SHELL`, `PATH`, `TERM`,
`XDG_SESSION_TYPE=wayland`, `XDG_SESSION_CLASS=user`, `XDG_RUNTIME_DIR`
(if the directory already exists, e.g. created by logind — dm does not
manage it itself).

Keyboard signals (SIGINT, SIGQUIT, SIGTSTP, SIGTTIN, SIGTTOU) are
intercepted in the greeter; in the child they are reset to defaults
before exec.

## Structure

- `auth.go` — scheme dispatch and password verification against
  `/etc/shadow`; sha256/sha512-crypt.
- `yescrypt.go` — pure Go port of the yescrypt reference
  implementation: setting string parsing, KDF (ROMix with pwxform),
  hash encoding.
- `passwd.go` — parsing `/etc/passwd` and `/etc/group`.
- `session.go` — launching the session with credentials and a login
  environment.
- `greeter.go` — tty prompts, password input without echo (termios).
- `main.go` — entry point and login loop.

## Limitations

- No PAM: only the `$y$`/`$5$`/`$6$` schemes are supported; md5-crypt,
  bcrypt, gost-yescrypt and other schemes are rejected. yescrypt hashes
  using a shared ROM (NROM) or the `g` upgrade field are not supported.
- No VT management (console switching, DRM) and no graphical greeter —
  text tty only.
- `XDG_RUNTIME_DIR` is not created: without logind it must be prepared
  externally.
