# kinu

Минимальный Linux-десктоп-стек на чистом Go (без cgo): Wayland-композитор,
display manager и IPC-брокер. Репозиторий — набор независимых Go-модулей,
по одному на компонент; корневого `go.mod`, Makefile и CI-конфигурации нет.

## Структура репозитория

Каждый компонент живёт в `package/<имя>/` и является отдельным Go-модулем
(`module github.com/xlsft/kinu/package/<имя>`, Go 1.25):

- `package/compositor` — минимальный Wayland-композитор. Сейчас работает
  во вложенном режиме (одно окно в host Wayland-сессии, клиентские окна
  рисуются внутри него). Подпакеты:
  - `proto` — проводной протокол Wayland: кодек сообщений, unix-сокет,
    передача fd через SCM_RIGHTS;
  - `server` — серверная сторона: wl_display/registry/compositor/shm/
    surface/seat/pointer/output и xdg-shell (wm_base, surface, toplevel,
    popup);
  - `output` — интерфейс между ядром и бэкендами вывода
    (`output.Backend`, `output.Callbacks`);
  - `backend` — вложенный бэкенд: окно на host-композиторе, презентация
    framebuffer'а через shm, ввод указателя от хоста;
  - `drm` — KMS-бэкенд: прямые ioctl к `/dev/dri/cardN` без libdrm,
    dumb-буферы и page flip (в разработке, из `main.go` пока не
    используется);
  - `comp` — ядро: стек окон, композитинг в framebuffer, маршрутизация
    ввода, интерактивные move/resize;
  - `main.go` — точка входа (`go build -o compositor .`).
  Зависимости: `github.com/neurlang/wayland`, `golang.org/x/sys`.
  Ограничения: только shm-буферы (xrgb8888/argb8888), без EGL/dmabuf;
  клавиатура не реализована (только указатель); без сабсурфейсов,
  clipboard/dnd, xdg-decoration.

- `package/dm` — минимальный display manager: текстовый гритер на tty,
  аутентификация по `/etc/shadow` (sha512-crypt `$6$` и sha256-crypt `$5$`
  по спецификации Дреппера, без PAM), запуск сессии от имени пользователя
  (`setsid`, controlling tty, supplementary groups). Файлы: `auth.go`,
  `passwd.go`, `session.go`, `greeter.go`, `main.go`. Зависимости:
  `golang.org/x/sys`. Запуск требует root. Ограничения: нет yescrypt
  (`$y$`), нет PAM, нет управления VT/DRM, `XDG_RUNTIME_DIR` не создаётся.

- `package/ipc` — IPC-брокер через unix-сокет, протокол JSON-по-строке
  (одна строка = одно сообщение). Только stdlib, зависимостей нет.
  - корневые файлы — библиотека (`Client`, `Server`, `Message`,
    `Register`/`Send`/`Request`/`Ping`/`Peers`);
  - `cmd/kinu` — CLI: `kinu serve|send|request|listen|ping|peers`;
  - `script/install.sh` / `uninstall.sh` — сборка в `~/.local/bin` и
    установка systemd user unit `script/kinu-ipc.service`.
  Путь сокета: `$KINU_IPC_SOCKET`, иначе `$XDG_RUNTIME_DIR/kinu-ipc.sock`,
  иначе `/tmp/kinu-ipc-<uid>.sock`; рядом flock-файл `.lock` против
  второго брокера.

## Сборка и тесты

Команды выполняются в каталоге конкретного модуля:

```sh
cd package/compositor && go build -o compositor .
cd package/dm         && go build -o dm .
cd package/ipc        && go build -o kinu ./cmd/kinu

cd package/ipc && go test ./... -race   # есть ipc_test.go
cd package/dm  && go test ./...         # auth_test.go, passwd_test.go
```

В compositor тестов нет; проверка — ручной запуск в Wayland-сессии
(`./compositor`, затем `WAYLAND_DISPLAY=<сокет> foot` и т.п.). dm при
запуске требует root (чтение `/etc/shadow`, setuid). Перед коммитом —
`go vet ./...` / `gofmt` по месту изменений.

## Запуск и деплой

- compositor: нужна запущенная host Wayland-сессия; бинарь печатает имя
  сокета, клиенты стартуют с `WAYLAND_DISPLAY=<имя>` (GPU-клиенты — с
  софтверным рендером, напр. `GSK_RENDERER=cairo` для GTK).
- dm: `sudo ./dm [-session "cmd"]` на свободной консоли (inittab или
  вручную); цикл: гритер → сессия → снова гритер.
- ipc: `./script/install.sh` ставит брокер как systemd user service
  (`kinu serve`), проверка — `kinu ping` → `pong`.

## Соглашения по коду

- Чистый Go, без cgo; зависимости только Go-модульные, их набор
  минимален — не добавляйте новые без необходимости.
- Комментарии в коде — на английском, doc-комментарии к экспортируемым
  символам в стиле godoc; README и пользовательская документация — на
  русском.
- Низкоуровневая работа с ОС — напрямую через `golang.org/x/sys/unix`
  (ioctl, mmap, termios, setsid), без внешних библиотек; структуры ядра
  зеркалятся вручную с compile-time проверками размеров
  (`unsafe.Sizeof`, см. `package/compositor/drm/drm.go`).
- Тесты — стандартный `testing`; в dm тестовые векторы sha-crypt взяты
  из спецификации Дреппера.

## Безопасность

- dm читает `/etc/shadow` и делает setuid — изменения в `auth.go`,
  `session.go`, `greeter.go` требуют особой осторожности: заблокированные
  (`!`, `*`) и беспарольные записи никогда не должны пускать; ввод пароля
  — без эха (termios).
- IPC-сокет живёт в `$XDG_RUNTIME_DIR` (или `/tmp` с uid в имени); не
  ослабляйте права и не убирайте flock.
- Не коммитьте собранные бинарники (`compositor/.gitignore`: `/compositor`,
  `*.log`).
