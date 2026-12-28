---
name: sshkeep
description: Use when 要在同一台机器（尤其远程主机）上连跑多条命令：sshkeep 常驻 SSH 会话，复用连接与 shell 状态。
---

# sshkeep — a persistent SSH session for agents

`sshkeep run <host> '<cmd>'`: a local daemon holds one `ssh -T`, writes each command to its stdin, and frames the reply with a random end marker plus the exit code. The session id is the ssh alias. Shell state (`cd`, exports, venv) persists across commands.

## Install (if `sshkeep` is not on PATH yet)

```bash
npm install -g @cassius0924/sshkeep      # linux / macOS; bundles the static binary, no Python/Go needed
```

or a prebuilt binary from https://github.com/Cassius0924/sshkeep/releases, or `go build -o sshkeep .` from source. Verify with `sshkeep selftest`.

## Usage

```
sshkeep run mybox 'cd /opt/app && source venv/bin/activate'
sshkeep run mybox 'python -c "import x; print(x.__file__)"'   # still in /opt/app and venv
sshkeep run mybox:2 'echo second session'                      # parallel session, own state
sshkeep run mybox 'sleep 30' -t 60                             # raise timeout (default 180s)
sshkeep list
sshkeep close mybox
sshkeep selftest                                               # local bash self-check, no ssh
```

For multi-step remote work use **one `sshkeep run` per command** — do not chain everything in one raw `ssh '... && ...'` call (you lose per-step exit codes and outputs, and quoting becomes fragile).

## Gotchas

- First `run` includes the handshake (~0.6–1.5s); later calls ~0.1–0.2s each.
- Timeout or dropped connection destroys the session (cd/env lost) and reports an error; the next `run` reopens it, so re-run your setup.
- An unclosed quote swallows the end marker → shows up as timeout; auto-recovers.
- stderr is merged into stdout and line order may interleave.
- No tty: interactive `sudo` / `vim` don't work; use `sudo -n`.
- Background jobs need `nohup cmd >/tmp/x.log 2>&1 &`, otherwise they die with the session.
- Idle sessions exit after 2h; logs in `~/.sshkeep/<id>.log`; key-based auth required (`BatchMode=yes`).
- Never put `exit` in a command: it closes the shell and destroys the session.
- When changing CLI behavior, update `sshkeep --help` (the only self-documenting entry point) and keep `sshkeep selftest` passing.
