# compositor

Минимальный Wayland-композитор на чистом Go. Сейчас работает во
вложенном режиме: открывает одно окно в существующей Wayland-сессии
и показывает окна клиентов внутри него. Полноценный DRM/KMS-бэкенд —
в разработке.

## Сборка

```
go build -o compositor .
```

Зависимости только Go-модульные (`neurlang/wayland`, `x/sys`), cgo не
требуется.

## Запуск

Нужна запущенная Wayland-сессия (host-композитор):

```
./compositor
```

Он напечатает сокет, например `wayland-2`. Клиенты запускаются с ним:

```
WAYLAND_DISPLAY=wayland-2 foot
WAYLAND_DISPLAY=wayland-2 gtk4-demo
```

Клиенты должны уметь shm (без GPU/dmabuf): например, GTK — с
`GSK_RENDERER=cairo`, чистые shm-клиенты — напрямую.

## Управление

- Перетаскивание окна — за его заголовок (клиент вызывает xdg move).
- Изменение размера — за края окна (xdg resize).
- Клик по окну поднимает его наверх.
- Прокрутка передаётся сфокусированному окну.

## Структура

- `proto` — проводной протокол Wayland: кодек сообщений, unix-сокет,
  передача файловых дескрипторов (SCM_RIGHTS).
- `server` — серверная сторона протокола: wl_display/wl_registry/
  wl_compositor/wl_shm/wl_surface/wl_seat/wl_pointer/wl_output и
  xdg-shell (xdg_wm_base, xdg_surface, xdg_toplevel, xdg_popup).
- `backend` — вложенный бэкенд: окно на host-композиторе, презентация
  framebuffer'а через shm, ввод указателя от хоста.
- `comp` — ядро: стек окон, композитинг в framebuffer, маршрутизация
  ввода, интерактивные move/resize.
- `main.go` — точка входа.

## Ограничения

- Только shm-буферы (xrgb8888/argb8888); GPU-клиенты (EGL/dmabuf) не
  поддерживаются.
- Клавиатура пока не реализована — только указатель.
- Без сабсурфейсов, clipboard/drag-and-drop, xdg-decoration
  (клиенты рисуют свои декорации).
