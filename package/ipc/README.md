# ipc

An IPC broker for exchanging data between kinu packages and processes
over a unix socket. The protocol is JSON over newlines (one line = one
message). No dependencies, stdlib only.

## Architecture

```
┌──────────┐   ┌──────────────┐   ┌──────────────┐
│ kinu CLI │──▶│ ipc broker   │──▶│ compositor   │
│ (one-shot)│◂──│ (kinu serve) │◂──│ (registered) │
└──────────┘   └──────────────┘   └──────────────┘
```

- **Broker** (`kinu serve`) holds the unix socket and routes messages
  between named peers.
- **Peers** (packages, long-lived processes) register a name via
  `Register` and receive messages addressed to them.
- **One-shot clients** (`kinu send` / `kinu request`) connect, send and
  disconnect; they have no name, so `from` is empty.

Request-response is correlated by the `id` field: the sender sets an
`id`, the broker remembers the origin and returns the `response`/`error`
with the same `id`.

## CLI

```
kinu serve                    run the broker (foreground, for systemd)
kinu send <peer> <json>       deliver a payload without waiting for a reply
kinu request <peer> <json>    deliver a payload and print the reply
kinu listen <name>            register as <name> and print incoming messages
kinu ping                     check that the broker is alive
kinu peers                    list registered peers
```

The payload for `send`/`request` can be passed as an argument or via
stdin:

```sh
kinu request compositor '{"surface":"list"}'
echo '{"cmd":"redraw"}' | kinu send compositor
```

## Socket path

1. `$KINU_IPC_SOCKET`, if set;
2. `$XDG_RUNTIME_DIR/kinu-ipc.sock`;
3. `/tmp/kinu-ipc-<uid>.sock` (fallback).

A `.lock` file (flock) is created next to the socket — a second broker
on the same socket will not start.

## API for packages

```go
import "github.com/xlsft/kinu/package/ipc"

// Long-lived peer
c, _ := ipc.Dial()
err := c.Register("compositor", func(ctx context.Context, msg ipc.Message) (any, error) {
    // msg.Payload is the json.RawMessage of the incoming data, msg.From is the sender's name.
    // The returned value is marshaled into the reply (if the message had an id).
    return result, nil
})

// One-shot client
c, _ := ipc.Dial()
defer c.Close()
c.Send("compositor", payload)                       // fire-and-forget
resp, err := c.Request(ctx, "compositor", payload)  // waits for a reply until ctx.Done()
names, err := c.Peers(ctx)
err = c.Ping(ctx)
```

## Protocol

One message per line, JSON:

```json
{"id":"a1b2...", "type":"send", "from":"cli", "to":"compositor", "payload":{...}}
```

| Field     | Purpose                                                   |
|-----------|-----------------------------------------------------------|
| `id`      | request/reply correlation; empty means fire-and-forget    |
| `type`    | `register` / `send` / `response` / `error` / `ping` / `peers` |
| `name`    | peer name (for `register`)                                |
| `from`    | sender, filled in by the broker                           |
| `to`      | recipient (for `send`)                                    |
| `payload` | arbitrary application data                                |
| `error`   | error description (for `error`)                           |

`ping` and `peers` are served by the broker itself; everything else is
routed to peers.

## Running as a service

```sh
./script/install.sh     # build into ~/.local/bin + systemd user unit + enable --now
./script/uninstall.sh   # stop and remove
systemctl --user status kinu-ipc
kinu ping               # -> pong
```

## Tests

```sh
go test ./... -race
```
