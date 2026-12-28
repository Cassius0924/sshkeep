// sshkeep - a persistent SSH session for agents.
//
// One local daemon holds a single `ssh -T` connection; every command is
// written to its stdin and framed by a random end marker carrying the exit
// code. Shell state (cd, exports, venv) survives between commands.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	initScript = `export PATH="$HOME/.local/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:$PATH"; export LANG=en_US.UTF-8 LC_ALL=en_US.UTF-8; cd "$HOME"`
	defaultTimeout = 180
)

var (
	stateDir = filepath.Join(homeDir(), ".sshkeep")
	sshArgs  = []string{"ssh", "-T", "-o", "BatchMode=yes", "-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3", "-o", "ConnectTimeout=10"}
)

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// Session is one live remote shell: a child process whose stdin takes commands.
type Session struct {
	tag string
	pat *regexp.Regexp
	cmd *exec.Cmd
	in  *os.File
	out *os.File
	buf []byte
}

func newSession(argv []string) (*Session, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = outW // stderr shares the stream; line order is not guaranteed
	if err := cmd.Start(); err != nil {
		inR.Close(); inW.Close(); outR.Close(); outW.Close()
		return nil, err
	}
	inR.Close()
	outW.Close() // parent must not hold the write end or reads never EOF
	tagBytes := make([]byte, 6)
	rand.Read(tagBytes)
	tag := fmt.Sprintf("__SSHKEEP_%s:END:", hex.EncodeToString(tagBytes))
	return &Session{
		tag: tag,
		pat: regexp.MustCompile("\n" + regexp.QuoteMeta(tag) + `(\d+)\n`),
		cmd: cmd,
		in:  inW,
		out: outR,
	}, nil
}

// run sends one command and blocks until its end marker shows up.
// Any error means the shell state is untrustworthy: the caller kills the session.
func (s *Session) run(command string, timeout int) (string, int, error) {
	// Wrap in { } to keep the last exit code; %s in printf is the marker prefix.
	payload := fmt.Sprintf("{\n%s\n}\n__sshkeep_rc=$?\nprintf '\\n%s%%s\\n' \"$__sshkeep_rc\"\n", command, s.tag)
	if _, err := s.in.WriteString(payload); err != nil {
		return "", 0, fmt.Errorf("write failed: %v", err)
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	tmp := make([]byte, 65536)
	for {
		if m := s.pat.FindSubmatchIndex(s.buf); m != nil {
			out := string(s.buf[:m[0]])
			rc, _ := strconv.Atoi(string(s.buf[m[2]:m[3]]))
			s.buf = append([]byte(nil), s.buf[m[1]:]...)
			return out, rc, nil
		}
		s.out.SetReadDeadline(deadline)
		n, err := s.out.Read(tmp)
		if n > 0 {
			s.buf = append(s.buf, tmp[:n]...)
			continue
		}
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return "", 0, fmt.Errorf("timeout after %ds", timeout)
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return "", 0, fmt.Errorf("timeout after %ds", timeout)
			}
			return "", 0, fmt.Errorf("connection closed; partial output: %q", tail(s.buf, 300))
		}
	}
}

func tail(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}

func (s *Session) kill() {
	if s.in != nil {
		s.in.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		s.cmd.Process.Kill()
		s.cmd.Wait()
	}
	if s.out != nil {
		s.out.Close()
	}
}

func sockPath(host string) string { return filepath.Join(stateDir, host+".sock") }
func logPath(host string) string  { return filepath.Join(stateDir, host+".log") }

type request struct {
	Cmd      string `json:"cmd"`
	Timeout  int    `json:"timeout"`
	Shutdown bool   `json:"shutdown"`
}

type response struct {
	Out   string `json:"out,omitempty"`
	RC    *int   `json:"rc,omitempty"`
	OK    *bool  `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

func intp(v int) *int    { return &v }
func boolp(v bool) *bool { return &v }

func serve(host string) {
	os.MkdirAll(stateDir, 0o755)
	path := sockPath(host)
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sshkeep: listen %s: %v\n", path, err)
		return
	}
	defer func() {
		ln.Close()
		os.Remove(path)
	}()
	os.Chmod(path, 0o600)

	// __selftest__ is the local-shell hook for selftest; "host:any" opens parallel sessions
	var argv []string
	if host == "__selftest__" {
		argv = []string{"/bin/bash"}
	} else {
		argv = append(append([]string{}, sshArgs...), strings.SplitN(host, ":", 2)[0])
	}
	s, err := newSession(argv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sshkeep: session %s init failed: %v\n", host, err)
		return
	}
	if _, _, err := s.run(initScript, 20); err != nil {
		fmt.Fprintf(os.Stderr, "sshkeep: session %s init failed: %v\n", host, err)
		s.kill()
		return
	}

	ul := ln.(*net.UnixListener)
loop:
	for {
		ul.SetDeadline(time.Now().Add(2 * time.Hour)) // idle sessions exit; next run reopens
		conn, err := ln.Accept()
		if err != nil {
			break // idle timeout or listener closed
		}
		rd := bufio.NewReader(conn)
		line, _ := rd.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) == 0 {
			conn.Close()
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			conn.Close()
			continue
		}
		if req.Shutdown {
			ln.Close()
			os.Remove(path)
			conn.Write([]byte("{\"ok\":true}\n"))
			conn.Close()
			break loop
		}
		if req.Timeout <= 0 {
			req.Timeout = defaultTimeout
		}
		out, rc, err := s.run(req.Cmd, req.Timeout)
		if err != nil {
			// Drop the socket first: the next client run must spawn a fresh daemon,
			// not connect to this dying one and read an empty response.
			ln.Close()
			os.Remove(path)
			writeJSON(conn, response{Error: err.Error()})
			conn.Close()
			break loop
		}
		writeJSON(conn, response{Out: out, RC: intp(rc)})
		conn.Close()
	}
	s.kill()
}

func writeJSON(w net.Conn, v response) {
	b, _ := json.Marshal(v)
	w.Write(append(b, '\n'))
}

func dial(host string) net.Conn {
	if c, err := net.DialTimeout("unix", sockPath(host), 5*time.Second); err == nil {
		return c
	}
	os.MkdirAll(stateDir, 0o755)
	lf, _ := os.OpenFile(logPath(host), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sshkeep: cannot locate own binary: %v\n", err)
		os.Exit(1)
	}
	cmd := exec.Command(exe, "_serve", host)
	cmd.Stdin = nil
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err == nil {
		cmd.Process.Release()
	}
	if lf != nil {
		lf.Close()
	}
	for i := 0; i < 200; i++ {
		time.Sleep(100 * time.Millisecond)
		if c, err := net.DialTimeout("unix", sockPath(host), 2*time.Second); err == nil {
			return c
		}
	}
	fmt.Fprintf(os.Stderr, "sshkeep: session %s failed to start; see %s\n", host, logPath(host))
	os.Exit(1)
	return nil
}

func send(host string, req request) response {
	conn := dial(host)
	defer conn.Close()
	b, _ := json.Marshal(req)
	conn.Write(append(b, '\n'))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if len(line) == 0 {
		fmt.Fprintf(os.Stderr, "sshkeep: session %s died; see %s\n", host, logPath(host))
		_ = err
		os.Exit(1)
	}
	var res response
	if err := json.Unmarshal(line, &res); err != nil {
		fmt.Fprintf(os.Stderr, "sshkeep: bad response from session %s: %v\n", host, err)
		os.Exit(1)
	}
	return res
}

const helpText = `usage: sshkeep [-h] {run,open,close,list,selftest} ...

sshkeep - a persistent SSH session for agents. A local daemon holds one
"ssh -T" connection and keeps shell state (cd, exports, venv) across commands,
so multi-step remote work is one "sshkeep run" per command instead of a chain
of plain ssh calls. Nothing has to be installed on the remote host.

Commands:
  run <host> <cmd> [-t seconds]   run one command in the session (opens it on
                                  first use). Prints the remote stdout+stderr
                                  and exits with the remote command's exit code.
                                  On timeout/connection loss: prints an error to
                                  stderr and exits 1; the session is destroyed.
                                  -t raises the timeout (default 180s).
  open <host>                     open a session without running a command
  close <host>                    close the session
  list                            list sessions: alive | stale
  selftest                        local bash self-check, no ssh involved

Host:
  <host> is an ssh alias from ~/.ssh/config (or any included file). Append
  ":name" for a parallel session on the same host (e.g. box:build; each has
  its own state). Requires key-based auth (BatchMode=yes, no password prompt)
  and a POSIX shell (bash/sh) as the remote login shell.

Examples:
  sshkeep run box 'cd /opt/app && source venv/bin/activate'
  sshkeep run box 'python -c "import x; print(x.__file__)"'   # cd + venv kept
  sshkeep run box:2 'echo other session'                      # fresh state
  sshkeep run box 'make' -t 600                               # slow command
  sshkeep list && sshkeep close box

Gotchas:
  state: cd/exports/venv persist while the session lives; do NOT put "exit" in
    a command (it closes the shell and destroys the session).
  failure: timeout or dropped connection destroys the session (state lost); the
    next run reopens it, so re-run your setup. Ambiguous state is never
    reported as success.
  output: stderr is merged into stdout and line order may interleave.
  no tty: sudo needs -n, interactive vim/less do not work.
  background jobs need nohup, otherwise they die with the session.
  idle sessions exit after 2h; state dir ~/.sshkeep/ (sockets, per-session logs).
`

var subHelp = map[string]string{
	"run":      "usage: sshkeep run <host> <cmd> [-t seconds]\n\nRuns <cmd> in the persistent session for <host> (opens it on first use).\nPrints remote stdout+stderr; exits with the remote exit code.\nErrors (timeout, lost connection) go to stderr with exit code 1.\nUse \":name\" on the host for a parallel session. Default timeout 180s.\n",
	"open":     "usage: sshkeep open <host>\n\nOpens the session without running a command.\n",
	"close":    "usage: sshkeep close <host>\n\nCloses the session and kills its ssh connection (state is lost).\n",
	"list":     "usage: sshkeep list\n\nLists sessions and whether they are alive or stale.\n",
	"selftest": "usage: sshkeep selftest\n\nRuns a local bash self-check without touching ssh.\n",
}

func help() {
	fmt.Print(helpText)
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		help()
		return
	}
	op := args[0]
	rest := args[1:]
	if h, ok := subHelp[op]; ok && len(rest) > 0 && (rest[0] == "-h" || rest[0] == "--help") {
		fmt.Print(h)
		return
	}
	switch op {
	case "run":
		if len(rest) < 2 {
			die("usage: sshkeep run <host> <cmd> [-t seconds]")
		}
		host, cmdArgs := rest[0], rest[1:]
		timeout := defaultTimeout
		var words []string
		for i := 0; i < len(cmdArgs); i++ {
			if cmdArgs[i] == "-t" || cmdArgs[i] == "--timeout" {
				if i+1 >= len(cmdArgs) {
					die("sshkeep: -t needs a value")
				}
				v, err := strconv.Atoi(cmdArgs[i+1])
				if err != nil {
					die("sshkeep: bad timeout %q", cmdArgs[i+1])
				}
				timeout = v
				i++
				continue
			}
			words = append(words, cmdArgs[i])
		}
		res := send(host, request{Cmd: strings.Join(words, " "), Timeout: timeout})
		if res.Error != "" {
			die("sshkeep: %s", res.Error)
		}
		os.Stdout.WriteString(res.Out)
		if res.RC != nil {
			os.Exit(*res.RC)
		}
	case "open":
		if len(rest) != 1 {
			die("usage: sshkeep open <host>")
		}
		if res := send(rest[0], request{Cmd: "true"}); res.Error != "" {
			die("sshkeep: %s", res.Error)
		}
		fmt.Printf("opened %s\n", rest[0])
	case "close":
		if len(rest) != 1 {
			die("usage: sshkeep close <host>")
		}
		if c, err := net.DialTimeout("unix", sockPath(rest[0]), 5*time.Second); err == nil {
			conn := c
			b, _ := json.Marshal(request{Shutdown: true})
			conn.Write(append(b, '\n'))
			bufio.NewReader(conn).ReadBytes('\n')
			conn.Close()
		}
		fmt.Printf("closed %s\n", rest[0])
	case "list":
		entries, _ := os.ReadDir(stateDir)
		names := []string{}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sock") {
				names = append(names, strings.TrimSuffix(e.Name(), ".sock"))
			}
		}
		sort.Strings(names)
		for _, h := range names {
			status := "stale"
			if c, err := net.DialTimeout("unix", filepath.Join(stateDir, h+".sock"), time.Second); err == nil {
				status = "alive"
				c.Close()
			}
			fmt.Printf("%-16s %s\n", h, status)
		}
		if len(names) == 0 {
			fmt.Println("no sessions")
		}
	case "selftest":
		selftest()
	case "_serve":
		if len(rest) != 1 {
			die("usage: sshkeep _serve <host>")
		}
		serve(rest[0])
	default:
		help()
		os.Exit(2)
	}
}

func selftest() {
	h := "__selftest__"
	check := func(cond bool, msg string) {
		if !cond {
			die("selftest failed: %s", msg)
		}
	}
	r := send(h, request{Cmd: "cd /tmp"})
	check(r.RC != nil && *r.RC == 0, "cd")
	check(strings.TrimSpace(send(h, request{Cmd: "pwd"}).Out) == "/tmp", "shell state lost")
	check(*send(h, request{Cmd: "export X=1"}).RC == 0, "export")
	check(send(h, request{Cmd: `echo -n "$X"`}).Out == "1", "env lost")
	check(*send(h, request{Cmd: "false"}).RC == 1, "exit code lost")
	both := send(h, request{Cmd: "echo err >&2; echo out"})
	check(strings.Contains(both.Out, "err") && strings.Contains(both.Out, "out"), "stderr dropped")
	check(send(h, request{Cmd: "sleep 5", Timeout: 1}).Error != "", "timeout not detected")
	check(strings.TrimSpace(send(h, request{Cmd: "echo back"}).Out) == "back", "no auto reopen")
	if c, err := net.DialTimeout("unix", sockPath(h), time.Second); err == nil {
		b, _ := json.Marshal(request{Shutdown: true})
		c.Write(append(b, '\n'))
		bufio.NewReader(c).ReadBytes('\n')
		c.Close()
	}
	fmt.Println("selftest ok")
}
