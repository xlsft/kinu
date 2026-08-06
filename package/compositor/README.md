# compositor

A minimal Wayland compositor in pure Go. It runs in two modes: nested
(a single window inside an existing Wayland session) and DRM/KMS (a full
session on a physical display, without libdrm or cgo).

## Build

```
go build -o compositor .
```

Only Go module dependencies (`neurlang/wayland`, `x/sys`); no cgo
required.

## Run

### Nested mode (default)

A running Wayland session (host compositor) is required:

```
./compositor
```

It prints a socket name, e.g. `wayland-2`. Clients are launched against
it:

```
WAYLAND_DISPLAY=wayland-2 foot
WAYLAND_DISPLAY=wayland-2 gtk4-demo
```

Clients must support shm (no GPU/dmabuf): for example, GTK with
`GSK_RENDERER=cairo`, or plain shm clients directly.

### DRM mode

Run from a VT (or a VM) as root:

```
./compositor -backend=drm
```

It picks the first connected connector and its preferred mode, takes
over the VT, and prints a socket name (e.g. `wayland-0`) — launch
clients with that `WAYLAND_DISPLAY` as above. Optional flags:
`-drm-device` (default: first existing of /dev/dri/card0..card15) and
`-tty` (default `/dev/tty`). Keyboard input is not supported yet —
pointer only.

## Controls

- Drag a window by its title bar (client issues xdg move).
- Resize by window edges (xdg resize).
- Clicking a window raises it to the top.
- Scroll events go to the focused window.

## Structure

- `proto` — Wayland wire protocol: message codec, unix socket,
  file descriptor passing (SCM_RIGHTS).
- `server` — server side of the protocol: wl_display/wl_registry/
  wl_compositor/wl_shm/wl_surface/wl_seat/wl_pointer/wl_output and
  xdg-shell (xdg_wm_base, xdg_surface, xdg_toplevel, xdg_popup).
- `backend` — nested backend: a window on the host compositor,
  framebuffer presentation via shm, pointer input from the host.
- `drm` — minimal KMS driver in pure Go: ioctls on /dev/dri/cardN,
  connector/mode discovery, dumb buffers, page flips.
- `evdev` — pointer input from /dev/input/eventN (motion, buttons,
  scroll).
- `drmb` — full-session backend: DRM output + evdev input + VT
  switching + software cursor.
- `comp` — the core: window stack, compositing into the framebuffer,
  input routing, interactive move/resize.
- `main.go` — entry point.

## Limitations

- shm buffers only (xrgb8888/argb8888); GPU clients (EGL/dmabuf) are not
  supported.
- No keyboard support yet — pointer only.
- No subsurfaces, clipboard/drag-and-drop, or xdg-decoration (clients
  draw their own decorations).
