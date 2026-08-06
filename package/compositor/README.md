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
`-tty` (default `/dev/tty`). Keyboard uses a built-in "us" layout.

### Testing the DRM backend in a VM

This is the checklist for the agent that boots the VM; the compositor
must be exercised as a real KMS session, not nested.

VM requirements:

- A KMS-capable virtual GPU: qemu `-vga std` (bochs-drm) or
  `virtio-vga` — either yields `/dev/dri/card0`.
- evdev input devices (`/dev/input/event*`) — default qemu PS/2 or
  virtio mouse is fine.
- Run everything as root (DRM master + VT ioctls).

Setup inside the VM:

```
# the binary is static pure Go; copy it in (9p/virtfs/scp)
go build -o compositor .            # on the host, then transfer
# test client (plain shm, no GPU needed):
go install github.com/neurlang/wayland/go-wayland-simple-shm@v0.4.3
```

Run and capture:

```
./compositor -backend=drm 2>&1 | tee /compositor.log
# expected early lines:
#   drm: /dev/dri/card0: <W>x<H>@<Hz> connector <id> crtc <id>
#   compositor listening on wayland-0
WAYLAND_DISPLAY=wayland-0 simple-shm &
```

Verification checklist (report each item's result back):

1. Log shows the `drm: ... connector ... crtc ...` line — modeset ok.
2. Screen shows a dark blue-purple gradient (compositor background).
3. Client window appears at ~(60,60): animated colored circles.
4. Software cursor (white arrow) follows the mouse; moving it over the
   window does not corrupt rendering.
5. Second client stacks above the first; clicking raises windows.
6. Failure reports: paste `/compositor.log` plus a photo/screenshot of
   the display. Typical failures: `set master` (not root / another DRM
   master), `no connected connector` (GPU lacks KMS), black screen
   after modeset (page-flip flow).

Known VM-specific notes:

- If the VM GPU has multiple connectors, the first connected one wins.
- VT switching is wired (SIGUSR1/SIGUSR2) but a single-VT VM run never
  exercises it.


## Controls

- Drag a window by its title bar (client issues xdg move).
- Resize by window edges (xdg resize).
- Clicking a window raises it to the top and gives it keyboard focus —
  typing goes to the clicked window.
- Scroll events go to the focused window.

## Structure

- `proto` — Wayland wire protocol: message codec, unix socket,
  file descriptor passing (SCM_RIGHTS).
- `server` — server side of the protocol: wl_display/wl_registry/
  wl_compositor/wl_shm/wl_surface/wl_seat/wl_pointer/wl_keyboard/
  wl_output and xdg-shell (xdg_wm_base, xdg_surface, xdg_toplevel,
  xdg_popup).
- `backend` — nested backend: a window on the host compositor,
  framebuffer presentation via shm, pointer and keyboard input from the
  host (the host keymap is forwarded to clients).
- `drm` — minimal KMS driver in pure Go: ioctls on /dev/dri/cardN,
  connector/mode discovery, dumb buffers, page flips.
- `evdev` — pointer and keyboard input from /dev/input/eventN (motion,
  buttons, scroll, keys).
- `drmb` — full-session backend: DRM output + evdev input + VT
  switching + software cursor.
- `comp` — the core: window stack, compositing into the framebuffer,
  input routing, interactive move/resize.
- `main.go` — entry point.

## Limitations

- shm buffers only (xrgb8888/argb8888); GPU clients (EGL/dmabuf) are not
  supported.
- Keyboard: the DRM mode uses a built-in "us" layout (nested mode
  forwards the host keymap); no key repeat yet.
- No subsurfaces, clipboard/drag-and-drop, or xdg-decoration (clients
  draw their own decorations).
