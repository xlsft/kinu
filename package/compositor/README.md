# compositor

A minimal Wayland compositor in pure Go. Currently it runs in nested
mode: it opens a single window inside an existing Wayland session and
shows client windows within it. A full DRM/KMS backend is in development.

## Build

```
go build -o compositor .
```

Only Go module dependencies (`neurlang/wayland`, `x/sys`); no cgo
required.

## Run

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
- `comp` — the core: window stack, compositing into the framebuffer,
  input routing, interactive move/resize.
- `main.go` — entry point.

## Limitations

- shm buffers only (xrgb8888/argb8888); GPU clients (EGL/dmabuf) are not
  supported.
- No keyboard support yet — pointer only.
- No subsurfaces, clipboard/drag-and-drop, or xdg-decoration (clients
  draw their own decorations).
