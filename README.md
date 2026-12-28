**English** | [简体中文](README.zh-CN.md)

# sshkeep — a persistent SSH session for agents

A single static binary with no runtime dependencies: a local daemon holds one `ssh -T` connection, and every command is written to its stdin and framed by a random end marker carrying the exit code. Shell state — `cd`, exports, an activated venv — survives between commands.

```bash
sshkeep run mybox 'cd /opt/app && source venv/bin/activate'
sshkeep run mybox 'python -c "import x; print(x.__file__)"'   # still /opt/app, still in the venv
```

**Nothing to install on the remote host**: no tmux, no helper script, no root.

## Why

Agent command interfaces usually spawn a fresh process per command:

- raw `ssh host 'cmd'`: a new handshake every time (0.6–1.5s), and a new shell that forgot the previous `cd`/env;
- so the agent has to restate context (paths, env vars) in every call — slow and token-hungry;
- remote `tmux` / `shpool` keep state, but require software on the remote, need a PTY, and make output/exit-code extraction messy.

`sshkeep` does one thing: turn "one live remote shell" into an object you can call repeatedly, where each call returns `{output, exit code}`.

## How it works

```
sshkeep run ──unix socket──▶ sshkeep _serve (local daemon) ──stdin/stdout──▶ ssh -T host ──▶ bash
```

Each command:

```bash
{
  <your command>
}
__sshkeep_rc=$?
printf '\n__SSHKEEP_<random tag>:END:%s\n' "$__sshkeep_rc"
```

The client waits for the marker line: everything before it is output, the number after it is the exit code. If the marker is lost (unclosed quote / hang / dropped connection) the session is destroyed and an error is returned, and the next `run` reopens automatically — stale shell state is never reported as success.

## How it compares

| Approach | Saves handshakes | Keeps shell state | Zero remote install | No PTY, exit codes | Agent-friendly CLI |
|---|---|---|---|---|---|
| raw `ssh host 'cmd'` | ❌ | ❌ | ✅ | ✅ | ✅ |
| OpenSSH `ControlMaster` | ✅ | ❌ (still a fresh shell each time) | ✅ | ✅ | ✅ |
| remote `tmux` / `shpool` | ✅ | ✅ | ❌ install needed | ❌ PTY, hard to extract rc | ⚠️ awkward |
| `sshkeep` | ✅ | ✅ | ✅ | ✅ | ✅ |

Existing neighbours (a 2026 wave): `opencode-ssh-session` (OpenCode plugin, same mechanism), `psh` (paramiko, needs a pip dependency), `remote-shell-mcp` (MCP shape), `shpool` (2k★, needs remote install). `sshkeep`'s trade-off: **one static binary, no runtime deps, pure client, plain CLI**.

## Benchmark: raw ssh vs sshkeep (same 10-step task)

Task: `cd` into a directory → set an env var → generate 5,000 lines → `wc` / `grep` / `mv` / `ls` / `echo` / `cat` / `du` / `pwd` / cleanup — 10 steps where each relies on the previous `cwd` and `$APP`. Four host/network paths: two from one server (public internet, VPN), two inside a single private LAN. Median of 3 runs; script in [`bench/bench.py`](bench/bench.py), raw data in `bench/results-host-*.json`.

Raw ssh makes one connection per step (the agent must restate `cd ... && export APP=... &&` every time); sshkeep opens the session in the setup call (before timing) and then sends commands as-is:

![benchmark](docs/bench.png)

| Host (network) | Handshake | raw ssh × 10 steps | sshkeep × 10 steps | Speedup | Command bytes sent by the agent |
|---|---|---|---|---|---|
| `host-a` (public internet, client on a server) | 0.66s | **6.68s** (0.67s/step) | **1.01s** (0.10s/step) | 6.6× | 891 → 297 (−67%) |
| `host-b` (private VPN, same client) | 1.65s | **14.91s** (1.49s/step) | **1.67s** (0.17s/step) | 8.9× | 891 → 297 (−67%) |
| `host-c` (same private LAN: Linux client → Windows/WSL target) | 0.02s | **0.15s** (0.015s/step) | **0.08s** (0.008s/step) | 1.8× | 891 → 297 (−67%) |
| `host-d` (same private LAN: Windows/WSL client → Linux target) | 0.24s | **2.47s** (0.25s/step) | **0.05s** (0.005s/step) | 53.7× | 891 → 297 (−67%) |

Notes on the LAN rows: both directions run inside one private LAN with the benchmark client living next to the target; the Windows side drives bash through WSL (sshd's default PowerShell does not run the POSIX task or the sshkeep end-marker).

Honest caveat: if the agent chains all 10 steps into **one `ssh` call with `&&`**, the total is 0.71s (host-a), 1.44s (host-b), 0.015s (host-c), 0.28s (host-d) — as fast or faster than sshkeep. That is expected: on a LAN the handshake is only 15–240ms, and even on the slow links a single `ssh` avoids the per-call process spawn and unix-socket round-trip. But chaining loses everything sshkeep exists for: a failure mid-chain stops the string (you can't tell which step, and you only get the last exit code), no per-step output, no interactive correction, and long chains are quote-bomb-prone. sshkeep is the price of **step-by-step execution with per-step exit codes and persistent shell state**.

## Usage

```
sshkeep run <host> '<cmd>'         run a command (opens the session if needed)
sshkeep run <host>:<name> '<cmd>'  parallel session on the same host, e.g. mybox:build
sshkeep run <host> '<cmd>' -t 600  raise the timeout (default 180s)
sshkeep open <host>                open a session without running anything
sshkeep close <host>               close a session
sshkeep list                       list sessions alive / stale
sshkeep selftest                   local bash self-check, no ssh involved
```

`host` is an alias from `~/.ssh/config` (or any included file). Key-based auth is required — `BatchMode=yes`, interactive password prompts are not supported.

### Install

**npm** (linux / macOS, x64 or arm64 — the package bundles the static binary; Node only runs a thin launcher):

```bash
npm install -g @cassius0924/sshkeep
```

**Prebuilt binary** from [GitHub Releases](https://github.com/Cassius0924/sshkeep/releases):

```bash
curl -L -o sshkeep https://github.com/Cassius0924/sshkeep/releases/latest/download/sshkeep-linux-amd64
chmod +x sshkeep && mv sshkeep ~/.local/bin/
sshkeep selftest
```

**From source** (Go 1.21+, stdlib only):

```bash
git clone https://github.com/Cassius0924/sshkeep && cd sshkeep
go build -o sshkeep . && ./sshkeep selftest
```

### For agents

```bash
hermes skills install https://raw.githubusercontent.com/Cassius0924/sshkeep/main/SKILL.md
```

Or drop [`SKILL.md`](SKILL.md) into your agent's skills directory, or paste `sshkeep --help` into its context. The only rule: **use one `sshkeep run` per step instead of a chain of raw ssh calls**.

## Known gotchas

- No tty: interactive `sudo` / `vim` don't work; use `sudo -n` or passwordless sudo.
- Timeout / dropped connection → the session is destroyed (`cd`/env lost) and reports an error; the next `run` reopens it (re-run your setup).
- An unclosed quote swallows the end marker, which shows up as a timeout; same auto-recovery.
- stderr is merged into stdout and line order may interleave (sshd uses a separate channel) — don't rely on error line positions.
- Background jobs need `nohup`, otherwise they die with the session.
- Idle sessions exit after 2 hours; dead sessions reopen on the next `run`.
- Session directory `~/.sshkeep/` (socket mode 0600, log at `<id>.log`).
- `exit` inside a command kills the shell itself and therefore destroys the session — don't use it to set an exit code.

## License

MIT
