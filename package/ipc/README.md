# ipc

IPC-брокер для обмена данными между пакетами и процессами kinu через unix-сокет.
Протокол — JSON поверх newline (одна строка = одно сообщение). Зависимостей нет, только stdlib.

## Архитектура

```
┌──────────┐   ┌──────────────┐   ┌──────────────┐
│ kinu CLI │──▶│ ipc-брокер   │──▶│ compositor   │
│ (one-shot)│◂──│ (kinu serve) │◂──│ (registered) │
└──────────┘   └──────────────┘   └──────────────┘
```

- **Брокер** (`kinu serve`) держит unix-сокет и маршрутизирует сообщения между именованными пирами.
- **Пиры** (пакеты, долгоживущие процессы) регистрируют имя через `Register` и получают адресованные им сообщения.
- **One-shot клиенты** (`kinu send` / `kinu request`) подключаются, отправляют и отключаются; имени у них нет, поэтому `from` пустой.

Запрос-ответ коррелируется по полю `id`: отправитель ставит `id`, брокер запоминает источник и возвращает `response`/`error` с тем же `id`.

## CLI

```
kinu serve                    запустить брокер (foreground, для systemd)
kinu send <peer> <json>       доставить payload без ожидания ответа
kinu request <peer> <json>    доставить payload и напечатать ответ
kinu listen <name>            зарегистрироваться как <name> и печатать входящие
kinu ping                     проверить, что брокер жив
kinu peers                    список зарегистрированных пиров
```

Payload для `send`/`request` можно передать аргументом или через stdin:

```sh
kinu request compositor '{"surface":"list"}'
echo '{"cmd":"redraw"}' | kinu send compositor
```

## Путь сокета

1. `$KINU_IPC_SOCKET`, если задан;
2. `$XDG_RUNTIME_DIR/kinu-ipc.sock`;
3. `/tmp/kinu-ipc-<uid>.sock` (fallback).

Рядом с сокетом создаётся `.lock`-файл (flock) — второй брокер на том же сокете не запустится.

## API для пакетов

```go
import "github.com/xlsft/kinu/package/ipc"

// Долгоживущий пир
c, _ := ipc.Dial()
err := c.Register("compositor", func(ctx context.Context, msg ipc.Message) (any, error) {
    // msg.Payload — json.RawMessage входящих данных, msg.From — имя отправителя.
    // Возвращаемое значение маршалится в ответ (если у сообщения был id).
    return result, nil
})

// One-shot клиент
c, _ := ipc.Dial()
defer c.Close()
c.Send("compositor", payload)                       // fire-and-forget
resp, err := c.Request(ctx, "compositor", payload)  // ждёт ответ до ctx.Done()
names, err := c.Peers(ctx)
err = c.Ping(ctx)
```

## Протокол

Одно сообщение на строку, JSON:

```json
{"id":"a1b2...", "type":"send", "from":"cli", "to":"compositor", "payload":{...}}
```

| Поле      | Назначение                                              |
|-----------|---------------------------------------------------------|
| `id`      | корреляция запроса и ответа; пустой — fire-and-forget   |
| `type`    | `register` / `send` / `response` / `error` / `ping` / `peers` |
| `name`    | имя пира (для `register`)                               |
| `from`    | отправитель, проставляет брокер                          |
| `to`      | получатель (для `send`)                                  |
| `payload` | произвольные данные приложения                           |
| `error`   | описание ошибки (для `error`)                            |

`ping` и `peers` обслуживает сам брокер, остальное маршрутизируется пирам.

## Запуск как сервис

```sh
./script/install.sh     # сборка в ~/.local/bin + systemd user unit + enable --now
./script/uninstall.sh   # остановить и удалить
systemctl --user status kinu-ipc
kinu ping               # -> pong
```

## Тесты

```sh
go test ./... -race
```
