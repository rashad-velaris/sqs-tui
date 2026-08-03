# sqs-tui

A terminal UI for Amazon SQS. Pick a queue, watch its depth live, send test
messages (FIFO included), and purge — without opening the console.

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea).

> Scope: this is a **send / monitor / purge** tool. It does not read or browse
> message contents — see [Limitations](#limitations).

## Features

- **Queue picker.** Lists every queue on the profile, filterable by name.
- **Live depth.** Messages available, in-flight, and delayed, auto-refreshed
  every 2 seconds, with a manual refresh on demand.
- **Send messages.** Multi-line composer (4 KB limit). For `.fifo` queues the
  message group and deduplication IDs are exposed as fields and auto-generated
  when left blank.
- **Purge, with a confirmation step.** Purging deletes every message in the
  queue and cannot be undone, so it asks first.
- **Modal keyboard model.** An *actions* mode for driving the queue and an
  *input* mode for typing, so a single keystroke can never be both a command
  and a character.
- **Activity log.** Timestamped result of each operation, kept to the last few
  lines.
- **Honest failures.** If a metrics fetch fails (expired credentials, missing
  permissions) the dashboard says so rather than showing a zero that reads like
  an empty queue.

## Install

```sh
go install github.com/rashad-velaris/sqs-tui@latest
```

Or build from source:

```sh
git clone https://github.com/rashad-velaris/sqs-tui
cd sqs-tui
go build -o sqs-tui .
./sqs-tui
```

Requires Go 1.26+.

## Usage

```sh
sqs-tui            # uses the "default" AWS profile
sqs-tui staging    # uses the "staging" profile
sqs-tui --help
```

## Prerequisites

- **AWS credentials via named profiles.** Uses the standard AWS credential
  chain (`~/.aws/config`, `~/.aws/credentials`), including SSO. It reads no
  credentials of its own and stores none.
- **IAM permissions.** `sqs:ListQueues`, `sqs:GetQueueAttributes`,
  `sqs:SendMessage`, and `sqs:PurgeQueue` (only if you purge). The region comes
  from the profile.

## Keybindings

### Queue list

| Key | Action |
| --- | --- |
| `↑` / `↓` | Move |
| `/` | Filter by queue name |
| `enter` | Open the queue |
| `q` / `esc` | Quit |

### Monitor — actions mode

| Key | Action |
| --- | --- |
| `i` | Write a message (switches to input mode) |
| `s` | Send the message |
| `g` | Edit the FIFO group / deduplication IDs |
| `C` | Clear the message body |
| `r` | Refresh metrics now |
| `p` | Purge every message in the queue — **asks to confirm** |
| `c` | Clear the activity log |
| `?` | Shortcut help |
| `b` / `esc` | Back to the queue list |

### Monitor — input mode

| Key | Action |
| --- | --- |
| `Tab` | Next field |
| `esc` | Back to actions mode |

`ctrl+c` quits from anywhere.

## A note on purge

`PurgeQueue` deletes **every** message in the queue, and AWS gives you no way
to undo it. The confirmation prompt names the queue before anything happens.
Note that SQS may take up to 60 seconds to finish a purge, and messages sent
during that window may also be deleted.

## Limitations

Not implemented:

- **Reading messages.** There is no `ReceiveMessage` support, so you cannot
  peek, browse, or delete individual messages. This is a sender/monitor, not a
  queue browser.
- **Dead-letter queue redrive.** No `StartMessageMoveTask`.
- **Queue management.** No create, delete, or attribute editing (visibility
  timeout, retention, redrive policy).
- **Message attributes.** Only the message body is sent; no custom attributes.
- The queue list is a single unpaginated `ListQueues` call, so accounts with
  more than 1000 queues will see a truncated list.
- Only one profile per process — run another instance for another account.

## Development

```sh
go build ./...
go vet ./...
```

Three files: `main.go` holds the top-level Bubble Tea model and profile
bootstrap, `queuelist.go` the queue picker, and `monitor.go` the dashboard,
composer, and SQS calls.

## License

[MIT](LICENSE)
