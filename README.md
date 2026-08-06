# kinu

A minimal Linux graphics stack written in pure Go: a Wayland compositor,
a display manager, and an IPC broker tying them together. No cgo, no C
libraries — only Go modules and direct kernel interfaces.

## Packages

- [`package/compositor`](package/compositor) — Wayland compositor. Runs in
  nested mode (a window inside an existing Wayland session); a DRM/KMS
  backend is in development. Supports shm clients, xdg-shell, pointer input.
- [`package/dm`](package/dm) — display manager: a text greeter on a tty,
  authentication against `/etc/shadow` (sha256/sha512-crypt, no PAM),
  launching the session with the user's privileges.
- [`package/ipc`](package/ipc) — IPC broker between packages over a unix
  socket (JSON over newlines), with the `kinu` CLI and a systemd user unit.

Each package is a separate Go module with its own detailed README.

## Build

```
cd package/compositor && go build -o compositor .
cd package/dm         && go build -o dm .
cd package/ipc        && go build -o kinu ./cmd/kinu
```

## Typical setup

`dm` runs on a tty, authenticates the user and starts their session with
`compositor`; the `ipc` broker (`kinu serve`) runs as a systemd user
service and provides a bus for controlling the compositor from other
components.

## Status

Early development. See the "Limitations" sections in the individual
package READMEs.
