<p align="center">
  <img src="https://github.com/user-attachments/assets/69437e75-2e72-4c22-9280-eef53c5fea5e" width="128" height="128">
</p>

<h1 align="center">Mutami</h1>

<p align="center">
  <b>Mutami stares intently at your Mutagen project folders and tidies them up when you're done with them.</b>
</p>

## Contents

- [Behind the name](#behind-the-name)
- [Why Mutami](#why-mutami)
- [How it works](#how-it-works)
- [Prerequisites](#prerequisites)
- [Quick start](#quick-start)
  - [Commands](#commands)
  - [Flags](#flags)
- [Running it as a service](#running-it-as-a-service)
  - [Option 1: user service (requires lingering)](#option-1-user-service-requires-lingering)
  - [Option 2: without lingering](#option-2-without-lingering)
- [Resuming after cleanup](#resuming-after-cleanup)
- [Limitations](#limitations)
- [Warnings](#warnings)
- [Development](#development)
- [License](#license)

## Behind the name

Mutami is **muta**(gen) + **mi**(ru). *Miru* (見る) means "to watch" or "to see" in Japanese.

Mutami keeps an eye on Mutagen. Unblinking.

## Why Mutami

Remote development often leaves unused project folders on your server. Over time, these folders can pile up, wasting disk space or RAM when using tmpfs. This can eventually lead to storage issues and failed builds or syncs.

Mutami takes care of the cleanup for you. It watches your Mutagen agent and removes marked project folders after the agent has been gone for a configurable period. Once you're done working, there's no reason to keep those copies around.

Your code stays on your laptop, Mutagen keeps the server copy in sync, and Mutami handles the cleanup.

No cron jobs or manual cleanup needed.

Mutagen doesn't provide automatic cleanup for this scenario, and existing alternatives come with their own limitations:

- **`mutagen sync terminate` keeps the files.** It removes the session, not the data on either side.
- **`afterTerminate` only runs on an intentional shutdown.** It won't run if your laptop closes, loses power, or drops its connection.
- **The server may not clean up automatically.** A leftover process, such as an orphaned VS Code server, or a session stuck in "closing" can keep a per-user tmpfs directory around.
- **Age-based cleaners only check file timestamps.** Tools such as `systemd-tmpfiles` cannot tell whether you're still connected, so they may delete files during an active session.

Mutami watches for the event that matters: **your Mutagen agent disappearing from the server** then it will clean the folders you explicitly handed over.

## How it works

Mutami runs as your user and only checks your processes and folders. It does not access other users' data.

**Folders Mutami can clean:**

- **Direct subfolders of a root:** `~/.mutami/*` and `/run/user/<uid>/.mutami/*`. Place a project there and Mutami will manage it. Add more roots with `-root <dir>` (repeatable).
- **Registered folders:** Run `mutami add <dir>` to register a folder, wherever it lives.

If a folder is neither inside a managed root nor registered, Mutami will never clean it.

**Cleanup process:**

1. Every `-interval` (30 seconds by default), Mutami checks the managed folders and looks for your `mutagen-agent` processes.
2. While any of your agents are running, all managed folders are kept.
3. Once no agent has been detected for `-wait` (20 minutes by default), Mutami do last checks before cleanup.
4. For each folder, Mutami:
   - Stops your processes whose working directory is inside that folder (SIGTERM, then SIGKILL after up to 3 seconds).
   - Deletes the folder using `rm -rf --one-file-system`.

## Prerequisites

| Requirement | Details |
|---|---|
| Server OS | Linux with `/proc`. The service setup below also requires systemd. |
| User | Run as the folder owner. Mutami refuses to run as root and needs no special privileges. |
| Mutagen | Tested with 0.18.1. The agent must run as your user and be named `mutagen-agent` (the default `~/.mutagen/agents/<version>/mutagen-agent`). |
| Sync target | A folder you own, either directly inside a managed root (`~/.mutami/my-app`, `/run/user/<uid>/.mutami/my-app`) or registered with `mutami add`. |
| SSH keepalive | The server's `sshd` must detect dead connections using `ClientAliveInterval` and `ClientAliveCountMax`. The agent exits only after its SSH connection closes. Without keepalive, a disconnected laptop may leave the agent running for hours, delaying cleanup. |
| Build | Go 1.24 or newer. Standard library only. |

Find your server UID with `id -u`.

You can place projects inside a default root so they do not need to be registered:

```yaml
sync:
  my-app:
    alpha: "."
    beta: "server:/run/user/100x/.mutami/my-app"
beforeCreate:
  - ssh server 'mkdir -p /run/user/100x/.mutami/my-app'
```

Alternatively, keep the project elsewhere and register it. `add` creates the folder if it does not exist. If the hook fails, Mutagen stops `mutagen project start`, making the problem visible:

```yaml
sync:
  my-app:
    alpha: "."
    beta: "server:/home/me/work/my-app"
beforeCreate:
  - ssh server 'mutami add /home/me/work/my-app'
```

To clean up immediately after an intentional project shutdown, use `remove` in `afterTerminate`. It applies Mutami's safety checks instead of running a bare `rm -rf`:

```yaml
afterTerminate:
  - ssh server 'mutami remove -y /run/user/100x/.mutami/my-app'
```

## Quick start

Download a prebuilt binary from the [latest release](https://github.com/ayatkyo/mutami/releases/latest) (Linux amd64 and arm64):

```sh
# Use arm64 instead of amd64 on ARM servers.
curl -L https://github.com/ayatkyo/mutami/releases/latest/download/mutami_linux_amd64.tar.gz | tar -xz mutami
```

Or build it yourself (no cgo required):

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o mutami .

# Or install directly from GitHub on a machine with Go:
go install github.com/ayatkyo/mutami@latest

# Copy the binary to the server and run it as the folder owner.
# Start with a dry run. It logs planned cleanup without stopping or deleting anything.
# A dry run can run alongside the regular instance.
./mutami -dry-run -wait 1m -interval 10s

# Run normally:
./mutami -wait 20m
```

### Commands

| Command | Description |
|---|---|
| `mutami add [dir]...` | Register folders for cleanup. Creates missing folders. Registration persists until you run `remove` or `forget`, so you only need to add a folder once. Relative paths are supported (`mutami add .`). |
| `mutami remove [-y] [dir]...` | Delete folders immediately, stopping processes inside them first, then unregister them. Prompts for confirmation in a terminal; use `-y` to skip the prompt (for hooks). Without arguments, opens a folder picker. |
| `mutami forget [dir]...` | Unregister folders without deleting their contents. Without arguments, opens a folder picker. |
| `mutami list` | List all managed folders, including registered paths that are currently missing. |
| `mutami prune` | Remove registrations for folders that no longer exist. Prints each removed path. |
| `mutami status` | Show whether Mutami is running, its PID, your Mutagen agent status, and managed folders. |
| `mutami version` | Show build information: module version, Git commit, and Go version. |

When `remove` or `forget` is run without arguments, a numbered picker appears. Select entries with `1,3`, `2-4`, or `all`. Leave the input empty to cancel.

`remove` only deletes folders Mutami manages: folders directly inside a default root or registered folders. It refuses all other paths and does not require the cleaner to be running.

Registered paths are stored in `~/.local/state/mutami/folders` (or `$XDG_STATE_HOME`), one path per line.

### Flags

| Flag | Default | Description |
|---|---|---|
| `-wait` | `20m` | How long no agent must be detected before cleanup starts. |
| `-interval` | `30s` | How often Mutami checks for agents and managed folders. |
| `-dry-run` | off | Log planned cleanup without stopping processes or deleting folders. |
| `-root` | — | Add a root whose direct subfolders are managed. Repeatable; the two default roots always apply. |

Example log:

```text
roots /home/me/.mutami /run/user/100x/.mutami, list /home/me/.local/state/mutami/folders (wait 20m0s, interval 30s, dry-run false)
tracking /run/user/100x/.mutami/my-app
no agent for 20m0s, cleaning /run/user/100x/.mutami/my-app
cleaned /run/user/100x/.mutami/my-app (stopped 0 processes)
```

## Running it as a service

Mutami must keep running while you're away. Use systemd rather than launching it from a terminal.

### Option 1: user service (requires lingering)

Create `~/.config/systemd/user/mutami.service`:

```ini
[Unit]
Description=Clean synced dev folders after the Mutagen agent exits

[Service]
ExecStart=%h/.local/bin/mutami -wait 20m
Restart=on-failure

[Install]
WantedBy=default.target
```

Install and enable the service:

```sh
install -D -m 0755 mutami ~/.local/bin/mutami
sudo loginctl enable-linger "$USER"      # one-time setup; requires root
systemctl --user enable --now mutami
journalctl --user -u mutami -f
```

**What is lingering?**

By default, systemd starts your user manager when you log in and stops it after your last session ends. That would also stop Mutami, right when you need it most.

Lingering keeps your user manager and its services running after logout. An administrator must enable it once with `loginctl enable-linger`. Run `loginctl disable-linger` to turn it off.

### Option 2: without lingering

If you cannot enable lingering, you have two alternatives:

- **Ask an administrator to enable lingering for your user.** Run `sudo loginctl enable-linger <user>` once. No changes to Mutami are needed.
- **Ask an administrator to install a system service that runs as your user, not root.** The template below supports multiple users. This option does not require lingering, but has not been tested yet.

  ```ini
  # /etc/systemd/system/mutami@.service
  [Unit]
  Description=Mutami for %i

  [Service]
  User=%i
  ExecStart=/usr/local/bin/mutami -wait 20m
  Restart=on-failure

  [Install]
  WantedBy=multi-user.target
  ```

  ```sh
  sudo install -m 0755 mutami /usr/local/bin/mutami
  sudo systemctl enable --now mutami@alice
  ```

Avoid `tmux` or `nohup` for long-running use. Depending on `KillUserProcesses`, the process may stop when your session ends, and it will not restart after a reboot.

Mutami refuses to run as root. A system service must set `User=` to the folder owner. Running one root process to manage every user's folders is outside Mutami's design.

## Resuming after cleanup

A server-side cleanup does not delete your laptop's copy. Your local files remain safe.

What happens next depends on the Mutagen session:

- If your laptop was disconnected, Mutagen recreates the server folder from your laptop when it reconnects.
- If the session survived (for example, after a long outage), Mutagen may report `Conflicts: 1` on the root. Recover by restarting the project:

```sh
mutagen project terminate
mutagen project start
```

## Limitations

- **Registrations persist.** Cleanup does not unregister a folder. If it is recreated, Mutami will clean it again when your agent disappears. Use `mutami forget <dir>` to stop managing it. (`remove` also deletes the folder.) Calling `add` from `beforeCreate` on every start is safe.
- **Only managed folders are cleaned.** A folder must be directly inside a managed root or explicitly registered.
- **Root contents are disposable.** Any folder directly inside `~/.mutami` or `/run/user/<uid>/.mutami` is eligible for cleanup, whether Mutagen synced it or not. Keep permanent projects elsewhere.
- **Custom roots and manual removal.** `remove` and `forget` recognize the default roots. A folder under a custom `-root` can be removed by path only if it is also registered.
- **Only direct children are included.** `~/.mutami/project` is managed; `~/.mutami/work/project` is not. Register nested folders or add their parent with `-root`.
- **Your home directory is off-limits.** Mutami cannot register or clean your home directory or any parent directory. It also refuses symlinks and paths that traverse symlinks.
- **All folders share one timer.** Any running Mutagen agent keeps all your managed folders. If one project disconnects while another remains active, the disconnected project's folder stays until every agent exits. Mutami does not map agents to individual folders.
- **The timer resets on restart.** When Mutami restarts, every folder gets a fresh wait period.
- **One instance per user.** A second instance exits with `already running (pid N)`. Use `mutami status` to inspect the running instance. Dry runs are exempt because they do not delete anything.
- **Cleanup is voluntary.** You can stop or disable your own Mutami process. This design cannot guarantee code removal when an administrator requires it.
- **Processes are matched by working directory.** Mutami does not stop a process that only has files open in a folder but has a different working directory. Such a process may keep deleted files' disk space in use until it exits.
- **Agent detection depends on Mutagen internals.** Mutami checks the agent's process name, which is not a documented stable interface. Recheck this behavior when upgrading Mutagen.

## Warnings

- **Cleanup is permanent.** Mutami deletes the folder and everything inside it. Treat the server copy as disposable. Commit and sync your work; never keep your only copy there.
- **Processes inside the folder are stopped.** Mutami terminates your processes whose working directory is inside the folder, including editor servers, dev servers, and shells. Test with `-dry-run` first.
- **Choose `-wait` carefully.** Set it longer than your worst expected network interruption. If it is too short, a Wi-Fi switch or laptop sleep may trigger cleanup. Your laptop copy can be restored, but unsynced changes made on the server will be lost.

## Development

```sh
go vet ./...
go test ./...
```

Tests use a fake scanner and cleaner, so they can run on any platform, including macOS, without `/proc`.

## License

[MIT](LICENSE)
