[English](README.md) | **简体中文**

# sshkeep — 给 agent 用的常驻 SSH 会话

单个静态二进制、零运行时依赖：本地起一个 daemon 持着一条 `ssh -T`，之后每条命令写进它的 stdin，靠随机界标切出输出和退出码。`cd` / `export` / `source venv` 这些 shell 状态跨命令保留。

```bash
sshkeep run mybox 'cd /opt/app && source venv/bin/activate'
sshkeep run mybox 'python -c "import x; print(x.__file__)"'   # 还在 /opt/app、还在 venv 里
```

**远端什么都不用装**：不用 tmux、不用 helper、不要 root。

## 为什么

给 agent 的命令执行接口通常是"每条命令起一个新进程"：

- 裸 `ssh host 'cmd'`：每次重新握手（0.6–1.5s），且新 shell 记不住上一条的 `cd`/env；
- Agent 只能把上下文（路径、环境变量）每条都重述一遍 —— 慢，而且费 token；
- 用远端 `tmux`/`shpool` 能保住状态，但要在远端装东西、走 PTY、输出和退出码不好取（边界难判断，stderr 混流）。

`sshkeep` 只做一件事：把"一条活着的远端 shell"变成一个可以反复调用的对象，每条命令返回 `{output, exit code}`。

## 原理

```
sshkeep run ──unix socket──▶ sshkeep _serve (本地 daemon) ──stdin/stdout──▶ ssh -T host ──▶ bash
```

每条命令：

```bash
{
  <你的命令>
}
__sshkeep_rc=$?
printf '\n__SSHKEEP_<随机tag>:END:%s\n' "$__sshkeep_rc"
```

客户端等到界标行出现，前面是输出、后面是退出码。界标丢了（未闭合引号 / 卡死 / 连接断）就销毁会话并报错，下次 `run` 自动重开 —— 不会把脏状态当成功返回。

## 对比

| 方案 | 省握手 | 保 shell 状态 | 远端零安装 | 无 PTY、带退出码 | 给 agent 的 CLI |
|---|---|---|---|---|---|
| 裸 `ssh host 'cmd'` | ❌ | ❌ | ✅ | ✅ | ✅ |
| OpenSSH `ControlMaster` | ✅ | ❌（每条还是新 shell） | ✅ | ✅ | ✅ |
| 远端 `tmux` / `shpool` | ✅ | ✅ | ❌ 要装 | ❌ 要 PTY、难取退出码 | ⚠️ 弯弯绕 |
| `sshkeep` | ✅ | ✅ | ✅ | ✅ | ✅ |

现有同类（2026 年冒出来的一批）：`opencode-ssh-session`（OpenCode 插件，同机制）、`psh`（paramiko，需 pip 装依赖）、`remote-shell-mcp`（MCP 形态）、`shpool`（2k★，需远端安装）。`sshkeep` 的取舍是**单静态二进制、无运行时依赖、纯客户端、命令行即可用**。

## 效率对比：裸 ssh vs sshkeep（同样 10 步任务）

任务：`cd` 到一个目录 → 设环境变量 → 生成 5000 行数据 → `wc` / `grep` / `mv` / `ls` / `echo` / `cat` / `du` / `pwd` / 清理，共 10 步，每步依赖上一步的 cwd 和 `$APP`。同一台机器、同一天实测，每模式跑 3 次取中位数；脚本见 [`bench/bench.py`](bench/bench.py)，原始数据在 `bench/results-host-*.json`。

裸 ssh 每步一条独立连接（agent 只能把 `cd ... && export APP=... &&` 每条重述）；sshkeep 在 setup 那一步把会话建好（不计入计时），之后每条原样发送：

![benchmark](docs/bench.png)

| 主机（同一客户端、同一天测） | 握手中位 | 裸 ssh × 10 步 | sshkeep × 10 步 | 提速 | 命令体积（agent 发出的字节） |
|---|---|---|---|---|---|
| `host-a`（公网） | 0.66s | **6.68s**（0.67s/步） | **1.01s**（0.10s/步） | 6.6× | 891 → 297（−67%） |
| `host-b`（私有 VPN） | 1.65s | **14.91s**（1.49s/步） | **1.67s**（0.17s/步） | 8.9× | 891 → 297（−67%） |

诚实补充：如果 agent 能**一条 `ssh` 用 `&&` 把 10 步串起来**，总耗时是 0.71s（host-a）/ 1.44s（host-b），和 sshkeep 差不多。但这样：中间一步失败整串就断（不知道断在哪、退出码只有最后一步的）、看不到每步输出、无法交互式纠错、命令拼得越长越容易引号翻车。sshkeep 是**逐步执行 + 每步独立退出码**的价格。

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
