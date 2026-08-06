# kinu

A minimal Linux desktop stack in pure Go (no cgo): a Wayland compositor,
a display manager, and an IPC broker. The repository is a set of
independent Go modules, one per component; there is no root `go.mod`,
Makefile, or CI configuration.

## Repository layout

Each component lives in `package/<name>/` and is a separate Go module
(`module github.com/xlsft/kinu/package/<name>`, Go 1.25):

- `package/compositor` — minimal Wayland compositor. Currently runs in
  nested mode (one window in the host Wayland session, client windows
  are rendered inside it). Subpackages:
  - `proto` — Wayland wire protocol: message codec, unix socket,
    fd passing via SCM_RIGHTS;
  - `server` — server side: wl_display/registry/compositor/shm/
    surface/seat/pointer/keyboard/output and xdg-shell (wm_base,
    surface, toplevel, popup);
  - `output` — interface between the core and output backends
    (`output.Backend`, `output.Callbacks`);
  - `backend` — nested backend: a window on the host compositor,
    framebuffer presentation via shm, pointer input from the host;
  - `drm` — KMS backend: direct ioctls to `/dev/dri/cardN` without
    libdrm, dumb buffers and page flip (work in progress, not yet used
    by `main.go`);
  - `comp` — the core: window stack, compositing into a framebuffer,
    input routing, interactive move/resize;
  - `main.go` — entry point (`go build -o compositor .`).
  Dependencies: `github.com/neurlang/wayland`, `golang.org/x/sys`.
  Limitations: shm buffers only (xrgb8888/argb8888), no EGL/dmabuf;
  keyboard uses a built-in "us" keymap in DRM mode (nested mode forwards
  the host keymap), no key repeat; no subsurfaces, clipboard/dnd, or
  xdg-decoration.

- `package/dm` — minimal display manager: a text greeter on a tty,
  authentication against `/etc/shadow` (sha512-crypt `$6$` and
  sha256-crypt `$5$` per Drepper's specification, no PAM), launching a
  session as the user (`setsid`, controlling tty, supplementary
  groups). Files: `auth.go`, `passwd.go`, `session.go`, `greeter.go`,
  `main.go`. Dependencies: `golang.org/x/sys`. Requires root to run.
  Limitations: no yescrypt (`$y$`), no PAM, no VT/DRM management,
  `XDG_RUNTIME_DIR` is not created.

- `package/ipc` — IPC broker over a unix socket, protocol is JSON per
  line (one line = one message). Stdlib only, no dependencies.
  - root files — the library (`Client`, `Server`, `Message`,
    `Register`/`Send`/`Request`/`Ping`/`Peers`);
  - `cmd/kinu` — CLI: `kinu serve|send|request|listen|ping|peers`;
  - `script/install.sh` / `uninstall.sh` — build into `~/.local/bin`
    and install the systemd user unit `script/kinu-ipc.service`.
  Socket path: `$KINU_IPC_SOCKET`, otherwise
  `$XDG_RUNTIME_DIR/kinu-ipc.sock`, otherwise `/tmp/kinu-ipc-<uid>.sock`;
  a `.lock` flock file sits next to it to prevent a second broker.

## Build and tests

Commands are run in the directory of the specific module:

```sh
cd package/compositor && go build -o compositor .
cd package/dm         && go build -o dm .
cd package/ipc        && go build -o kinu ./cmd/kinu

cd package/ipc && go test ./... -race   # ipc_test.go exists
cd package/dm  && go test ./...         # auth_test.go, passwd_test.go
```

The compositor has no unit tests. Verification: nested mode runs inside
a Wayland session (`./compositor`, then `WAYLAND_DISPLAY=<socket> foot`
etc.); the DRM backend is verified in a VM by a dedicated agent —
see "Testing the DRM backend in a VM" in `package/compositor/README.md`
(do not launch VMs or touch the host display/input from a coding agent).
dm requires root at runtime (reading `/etc/shadow`, setuid).
Before committing — `go vet ./...` / `gofmt` on the changed areas.

## Running and deployment

- compositor: requires a running host Wayland session; the binary prints
  the socket name, clients are started with `WAYLAND_DISPLAY=<name>`
  (GPU clients — with software rendering, e.g. `GSK_RENDERER=cairo` for
  GTK).
- dm: `sudo ./dm [-session "cmd"]` on a free console (inittab or
  manually); the cycle is: greeter → session → greeter again.
- ipc: `./script/install.sh` installs the broker as a systemd user
  service (`kinu serve`), verification — `kinu ping` → `pong`.

## Code conventions

- Pure Go, no cgo; only Go-module dependencies, kept to a minimum — do
  not add new ones unless necessary.
- Code comments are in English, doc comments on exported symbols in
  godoc style; READMEs and user-facing documentation are in Russian.
- Low-level OS work is done directly via `golang.org/x/sys/unix`
  (ioctl, mmap, termios, setsid), without external libraries; kernel
  structs are mirrored by hand with compile-time size checks
  (`unsafe.Sizeof`, see `package/compositor/drm/drm.go`).
- Tests use the standard `testing` package; in dm the sha-crypt test
  vectors are taken from Drepper's specification.

## Security

- dm reads `/etc/shadow` and does setuid — changes to `auth.go`,
  `session.go`, `greeter.go` require extra care: locked (`!`, `*`) and
  passwordless entries must never authenticate; password input is done
  without echo (termios).
- The IPC socket lives in `$XDG_RUNTIME_DIR` (or `/tmp` with the uid in
  the name); do not weaken permissions or remove the flock.
- Do not commit built binaries (`compositor/.gitignore`: `/compositor`,
  `*.log`).
