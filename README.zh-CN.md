[English](README.md) | **简体中文**

![npm](https://img.shields.io/npm/v/@cassius0924/sshkeep.svg) ![license](https://img.shields.io/badge/license-MIT-blue.svg) ![platform](https://img.shields.io/badge/platform-linux%20%7C%20macOS-lightgrey)

# sshkeep — 给 agent 用的常驻 SSH 会话

本地起一个 daemon 持着一条 `ssh -T`，之后每条命令都跑在同一个活着的 shell 里，返回输出和远端退出码。`cd` / `export` / `source venv` 这些 shell 状态跨命令保留。单个静态二进制，零运行时依赖。

```bash
sshkeep run mybox 'cd /opt/app && source venv/bin/activate'
sshkeep run mybox 'python -c "import x; print(x.__file__)"'   # 还在 /opt/app、还在 venv 里
```

**远端什么都不用装**：不用 tmux、不用 helper、不要 root。

> [!TIP]
> **想让 agent 自己装？** 把这句话贴给它：
> `安装 sshkeep：https://github.com/Cassius0924/sshkeep（npm install -g @cassius0924/sshkeep），把 https://raw.githubusercontent.com/Cassius0924/sshkeep/main/SKILL.md 装进你的 skills，之后所有多步远程 shell 操作都用 sshkeep run。`

## 为什么

给 agent 的命令执行接口通常是"每条命令起一个新进程"：

- 裸 `ssh host 'cmd'`：每次重新握手（0.6–1.5s），且新 shell 记不住上一条的 `cd`/env；
- Agent 只能把上下文（路径、环境变量）每条都重述一遍 —— 慢，而且费 token；
- 用远端 `tmux`/`shpool` 能保住状态，但要在远端装东西、走 PTY、输出和退出码不好取（边界难判断，stderr 混流）。

`sshkeep` 只做一件事：把"一条活着的远端 shell"变成一个可以反复调用的对象，每条命令返回 `{output, exit code}`。

## 对比

| 方案 | 省握手 | 保 shell 状态 | 远端零安装 | 无 PTY、带退出码 | 给 agent 的 CLI |
|---|---|---|---|---|---|
| 裸 `ssh host 'cmd'` | ❌ | ❌ | ✅ | ✅ | ✅ |
| OpenSSH `ControlMaster` | ✅ | ❌（每条还是新 shell） | ✅ | ✅ | ✅ |
| 远端 `tmux` / `shpool` | ✅ | ✅ | ❌ 要装 | ❌ 要 PTY、难取退出码 | ⚠️ 弯弯绕 |
| `sshkeep` | ✅ | ✅ | ✅ | ✅ | ✅ |

现有同类（2026 年冒出来的一批）：`opencode-ssh-session`（OpenCode 插件，同机制）、`psh`（paramiko，需 pip 装依赖）、`remote-shell-mcp`（MCP 形态）、`shpool`（2k★，需远端安装）。`sshkeep` 的取舍是**单静态二进制、无运行时依赖、纯客户端、命令行即可用**。

## 效率对比：裸 ssh vs sshkeep（同样 10 步任务）

任务：`cd` 到一个目录 → 设环境变量 → 生成 5000 行数据 → `wc` / `grep` / `mv` / `ls` / `echo` / `cat` / `du` / `pwd` / 清理，共 10 步，每步依赖上一步的 cwd 和 `$APP`。四条主机/网络路径：一台服务器出发的两条（公网、VPN）+ 同一个私有局域网内的两条。每模式跑 3 次取中位数；脚本见 [`bench/bench.py`](bench/bench.py)，原始数据在 `bench/results-host-*.json`。

裸 ssh 每步一条独立连接（agent 只能把 `cd ... && export APP=... &&` 每条重述）；sshkeep 在 setup 那一步把会话建好（不计入计时），之后每条原样发送：

![benchmark](docs/bench.png)

| 主机（网络） | 握手中位 | 裸 ssh × 10 步 | sshkeep × 10 步 | 提速 | 命令体积（agent 发出的字节） |
|---|---|---|---|---|---|
| `host-a`（公网，客户端在服务器上） | 0.66s | **6.68s**（0.67s/步） | **1.01s**（0.10s/步） | 6.6× | 891 → 297（−67%） |
| `host-b`（私有 VPN，同上客户端） | 1.65s | **14.91s**（1.49s/步） | **1.67s**（0.17s/步） | 8.9× | 891 → 297（−67%） |
| `host-c`（同一私有局域网：Linux 客户端 → Windows/WSL 目标） | 0.02s | **0.15s**（0.015s/步） | **0.08s**（0.008s/步） | 1.8× | 891 → 297（−67%） |
| `host-d`（同一私有局域网：Windows/WSL 客户端 → Linux 目标） | 0.24s | **2.47s**（0.25s/步） | **0.05s**（0.005s/步） | 53.7× | 891 → 297（−67%） |

局域网两行说明：两个方向都在同一个私有局域网内、客户端与目标相邻；Windows 一侧通过 WSL 的 bash 执行（sshd 默认 PowerShell 跑不了这套 POSIX 任务和 sshkeep 界标）。

诚实补充：如果 agent 能**一条 `ssh` 用 `&&` 把 10 步串起来**，总耗时是 0.71s（host-a）、1.44s（host-b）、0.015s（host-c）、0.28s（host-d）——和 sshkeep 持平甚至更快。这符合预期：局域网上握手只有 15–240ms，即使在慢链路上一条 `ssh` 也省掉了逐次进程启动 + unix socket 往返。但串起来丢掉的是 sshkeep 存在的意义：中间一步失败整串就断（不知道断在哪、退出码只有最后一步的）、看不到每步输出、无法交互式纠错、命令拼得越长越容易引号翻车。sshkeep 是**逐步执行 + 每步独立退出码 + 持久 shell 状态**的价格。

## 用法

```
sshkeep run <host> '<cmd>'          跑一条命令（会话不存在会自动开）
sshkeep run <host>:<name> '<cmd>'   同一主机开并行会话，如 mybox:build
sshkeep run <host> '<cmd>' -t 600   慢命令调超时（默认 180s）
sshkeep open <host>                 只开会话
sshkeep close <host>                关会话
sshkeep list                        列出会话 alive / stale
sshkeep selftest                    本地 bash 自检，不开 ssh
```

`host` 就是 `~/.ssh/config` 里的别名（include 的文件里的也算）。免密登录（key / ssh-agent）**必须**：`BatchMode=yes`，不支持交互输密码。

### 安装

**npm**（linux / macOS，x64 或 arm64；包内自带静态二进制，Node 只负责启动）：

```bash
npm install -g @cassius0924/sshkeep
```

**GitHub Releases 预编译二进制**：

```bash
curl -L -o sshkeep https://github.com/Cassius0924/sshkeep/releases/latest/download/sshkeep-linux-amd64
chmod +x sshkeep && mv sshkeep ~/.local/bin/
sshkeep selftest
```

**从源码构建**（Go 1.21+，纯 stdlib）：

```bash
git clone https://github.com/Cassius0924/sshkeep && cd sshkeep
go build -o sshkeep . && ./sshkeep selftest
```

### 给 agent 用

```bash
hermes skills install https://raw.githubusercontent.com/Cassius0924/sshkeep/main/SKILL.md
```

或者把本仓库的 [`SKILL.md`](SKILL.md) 放进你的 agent 的 skills 目录，或直接把 `sshkeep --help` 贴给它。核心规则只有一句：**多步远程操作每条用 `sshkeep run`，不要一串裸 ssh**。

## 已知坑

- 无 tty：交互式 `sudo` / `vim` 不行，用 `sudo -n` 或设免密 sudo。
- 超时 / 断线 → 会话销毁（cd/env 丢）并报错；下次 `run` 自动重开，重开后要重跑 setup。
- 未闭合引号会吞界标，表现为 timeout，同样自动恢复。
- stderr 并进 stdout，行序可能乱（sshd 独立通道），别依赖错误行位置。
- 后台任务要 `nohup`，否则随会话消失。
- 空置 2 小时自动退出；死会话下次 `run` 自动重开。
- 会话目录 `~/.sshkeep/`（socket 权限 0600，日志 `<id>.log`）。
- 命令里写 `exit` 会把 shell 本身关掉，从而销毁会话——别用它来设退出码。

## License

MIT
