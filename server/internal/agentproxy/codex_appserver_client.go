package agentproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// codexAppServerClient is a small JSONL client for
// `codex app-server --listen stdio://`. Unlike exec-server, app-server exposes
// Codex's thread/turn protocol. Agentproxy keeps one client per workspace
// session so a single app-server process can serve multiple turns.
type codexAppServerClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	cancel context.CancelFunc

	// runtimeSig fingerprints the spawn config (command, env, model, sandbox,
	// approval, configArgs, roots) this client was started with. The session
	// compares it against the freshly resolved runtime on every turn: a change
	// (provider bound/unbound, model or env edited) retires and respawns the
	// app-server instead of silently keeping the stale config of the live one.
	runtimeSig string

	// loopDone closes when the session's event loop for this client has fully
	// returned. Respawning waits on it so the old loop's cleanup cannot race
	// with the new process's plumbing.
	loopDone chan struct{}

	// stderrBuf captures the app-server's stderr. A startup failure (bad
	// flag, broken config, auth error) prints HERE — the process then exits
	// and the only thing the session used to see was "exited unexpectedly"
	// with zero context. StderrTail surfaces the real reason.
	stderrBuf *limitedBuffer

	closeOnce sync.Once
	waitOnce  sync.Once
	waitErr   error
	nextID    atomic.Int64
	mu        sync.Mutex
	pending   map[int64]chan codexAppServerResponse
	events    chan codexAppServerNotification
	done      chan struct{}

	// killRequested marks a death niuniu itself decided on (killProcess — user
	// Stop, idle reaper, turn watchdog, session removal) as opposed to a real
	// crash. The session's event loop checks it on process exit: a deliberate
	// kill must not surface "exited unexpectedly" to the chat nor log an ERROR
	// — that mislabeled every idle reaping as a system failure. Set before
	// Close(); read by the event loop goroutine.
	killRequested atomic.Bool
}

// codexEventsBuffer is the notification buffer between the app-server reader
// and the session's event consumer. 512 (was 128): a long turn produces a
// dense delta/item stream while the consumer persists each tool_result to the
// database — the wider buffer rides out consumer hiccups; the REAL guarantee
// is that terminal notifications (turn/completed etc.) block instead of being
// shed (see readLoop's deliver).
const codexEventsBuffer = 512

type codexAppServerResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type codexAppServerNotification struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type codexAppServerThreadStartParams struct {
	Cwd                string   `json:"cwd"`
	Ephemeral          bool     `json:"ephemeral"`
	SessionStartSource string   `json:"sessionStartSource"`
	Model              string   `json:"model,omitempty"`
	Sandbox            string   `json:"sandbox,omitempty"`
	ApprovalPolicy     string   `json:"approvalPolicy,omitempty"`
	RuntimeRoots       []string `json:"runtimeWorkspaceRoots,omitempty"`
}

type codexAppServerThreadResumeParams struct {
	ThreadID       string   `json:"threadId"`
	Cwd            string   `json:"cwd,omitempty"`
	Model          string   `json:"model,omitempty"`
	Sandbox        string   `json:"sandbox,omitempty"`
	ApprovalPolicy string   `json:"approvalPolicy,omitempty"`
	RuntimeRoots   []string `json:"runtimeWorkspaceRoots,omitempty"`
	ExcludeTurns   bool     `json:"excludeTurns,omitempty"`
}

type codexAppServerThreadStartResponse struct {
	Thread struct {
		ID        string `json:"id"`
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
		Status    struct {
			Type string `json:"type"`
		} `json:"status"`
	} `json:"thread"`
	Model          string   `json:"model"`
	Cwd            string   `json:"cwd"`
	RuntimeRoots   []string `json:"runtimeWorkspaceRoots"`
	ApprovalPolicy string   `json:"approvalPolicy"`
}

type codexAppServerTurnStartParams struct {
	ThreadID       string           `json:"threadId"`
	Input          []map[string]any `json:"input"`
	Cwd            string           `json:"cwd,omitempty"`
	Model          string           `json:"model,omitempty"`
	ApprovalPolicy string           `json:"approvalPolicy,omitempty"`
	SandboxPolicy  map[string]any   `json:"sandboxPolicy,omitempty"`
	RuntimeRoots   []string         `json:"runtimeWorkspaceRoots,omitempty"`
}

type codexAppServerTurnStartResponse struct {
	Turn struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"turn"`
}

func startCodexAppServerClient(ctx context.Context, command string, configArgs, env []string) (*codexAppServerClient, error) {
	if command == "" {
		command = "codex"
	}
	// -c 覆盖是 codex 根命令的全局参数，必须位于 app-server 子命令之前。
	argv := append(append([]string{}, configArgs...), "app-server", "--listen", "stdio://")
	cmdCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(cmdCtx, command, argv...)
	cmd.SysProcAttr = codexAppServerSysProcAttr()
	if len(env) > 0 {
		cmd.Env = env
	}
	stderrBuf := newLimitedBuffer(16 * 1024)
	cmd.Stderr = stderrBuf
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("app-server stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("app-server stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("app-server start: %w", err)
	}

	c := &codexAppServerClient{
		cmd:       cmd,
		stdin:     stdin,
		stdout:    stdout,
		cancel:    cancel,
		stderrBuf: stderrBuf,
		pending:   make(map[int64]chan codexAppServerResponse),
		events:    make(chan codexAppServerNotification, codexEventsBuffer),
		done:      make(chan struct{}),
	}
	go c.readLoop(stdout)
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *codexAppServerClient) initialize(ctx context.Context) error {
	var out struct {
		UserAgent      string `json:"userAgent"`
		CodexHome      string `json:"codexHome"`
		PlatformFamily string `json:"platformFamily"`
		PlatformOS     string `json:"platformOs"`
	}
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "niuniu",
			"title":   "Niuniu",
			"version": "0.0.0",
		},
		"capabilities": map[string]any{"experimentalApi": true},
	}, &out); err != nil {
		return err
	}
	return c.notify("initialized", map[string]any{})
}

func (c *codexAppServerClient) StartThread(ctx context.Context, params codexAppServerThreadStartParams) (codexAppServerThreadStartResponse, error) {
	var out codexAppServerThreadStartResponse
	err := c.call(ctx, "thread/start", params, &out)
	return out, err
}

func (c *codexAppServerClient) ResumeThread(ctx context.Context, params codexAppServerThreadResumeParams) (codexAppServerThreadStartResponse, error) {
	var out codexAppServerThreadStartResponse
	err := c.call(ctx, "thread/resume", params, &out)
	return out, err
}

func (c *codexAppServerClient) StartTurn(ctx context.Context, params codexAppServerTurnStartParams) (codexAppServerTurnStartResponse, error) {
	var out codexAppServerTurnStartResponse
	err := c.call(ctx, "turn/start", params, &out)
	return out, err
}

func (c *codexAppServerClient) Events() <-chan codexAppServerNotification {
	return c.events
}

// StderrTail returns the last n bytes of the app-server's stderr — the real
// reason behind an unexpected exit (bad flag, broken config, auth failure all
// print here; stdout carries only the JSON protocol).
func (c *codexAppServerClient) StderrTail(n int) string {
	if c.stderrBuf == nil {
		return ""
	}
	return c.stderrBuf.String()
}

// codexAppServerGracePeriod bounds how long Close() waits after SIGTERM before
// escalating to a force kill. Var so tests can shrink it. Kept short: SIGTERM
// (and the stdin EOF before it) makes a healthy app-server exit in
// milliseconds; a wedged one must not delay Stop/watchdog/cleanup by seconds.
var codexAppServerGracePeriod = time.Second

// codexAppServerDrainTimeout bounds how long Close() waits for readLoop to
// finish AFTER the process (group) has been killed. A descendant that inherited
// the stdout pipe would keep readLoop blocked on read forever; once this
// elapses Close closes the pipe itself to release the reader.
var codexAppServerDrainTimeout = 300 * time.Millisecond

// Close tears the app-server down. Escalation order matters: codex removes its
// <CODEX_HOME>/thread-writer-locks/<thread-id>.lock ONLY on a clean exit — a
// hard SIGKILL leaks the lock and wedges every later thread/resume of that
// session ("thread already has an active writer"). So: stdin EOF (peer hung
// up) + SIGTERM first, and only if the process is still alive after the grace
// period, SIGKILL the whole process group. Windows has no signals to speak of
// — straight to the tree kill there.
//
// CRITICAL: Close must never wait for stdout EOF unboundedly before SIGKILL.
// `c.done` only closes when readLoop hits EOF on stdout; if a tool child
// inherited stdout (or codex ignores SIGTERM while busy), the pipe never
// closes and the old Close blocked forever — Stop/watchdog/session teardown
// hung and the app-server was never killed ("不能及时杀死").
func (c *codexAppServerClient) Close() error {
	c.closeOnce.Do(func() {
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		c.stopProcess()
	})
	c.awaitReadLoop()
	c.waitOnce.Do(func() {
		if c.cmd != nil {
			if err := c.cmd.Wait(); err != nil {
				// A deliberate teardown ends the child by signal / tree-kill, so
				// cmd.Wait reports *exec.ExitError ("signal: terminated"). That is
				// the expected outcome of Close, not a teardown failure.
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					c.waitErr = err
				}
			}
		}
	})
	return c.waitErr
}

// stopProcess sends a graceful stop request, escalates to a whole-tree SIGKILL
// after the bounded grace period, and sweeps any descendants left behind by a
// clean leader exit. Always returns within ~codexAppServerGracePeriod.
func (c *codexAppServerClient) stopProcess() {
	if c.cmd == nil || c.cmd.Process == nil {
		if c.cancel != nil {
			c.cancel()
		}
		return
	}
	pid := c.cmd.Process.Pid
	if runtime.GOOS == "windows" {
		_ = killPIDTree(pid)
		if c.cancel != nil {
			c.cancel()
		}
		return
	}
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(codexAppServerGracePeriod)
	defer timer.Stop()
	select {
	case <-c.done:
		// Exited within the grace window — the clean path.
	case <-timer.C:
		// SIGTERM ignored/wedged: force-kill the app-server AND its tool
		// children (own process group via Setpgid).
		_ = killPIDTree(pid)
		if c.cancel != nil {
			c.cancel()
		}
	}
	// A clean leader exit does not guarantee its forked tool children are
	// gone; sweep the process group's remnants so Stop leaves nothing behind.
	// The leader is still un-reaped here, so its pid/pgid cannot be reused.
	_ = killPIDTree(pid)
}

// awaitReadLoop waits for readLoop to finish, closing stdout to unblock it if
// the (already dead) process's descendants keep the pipe open.
func (c *codexAppServerClient) awaitReadLoop() {
	if c.done == nil {
		return
	}
	select {
	case <-c.done:
		return
	case <-time.After(codexAppServerDrainTimeout):
	}
	if c.stdout != nil {
		_ = c.stdout.Close()
	}
	<-c.done
}

func (c *codexAppServerClient) call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan codexAppServerResponse, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.writeJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("app-server %s: %s", method, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("app-server %s response decode: %w", method, err)
			}
		}
		return nil
	case <-c.done:
		return fmt.Errorf("app-server %s: process exited", method)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *codexAppServerClient) notify(method string, params any) error {
	return c.writeJSON(map[string]any{"method": method, "params": params})
}

func (c *codexAppServerClient) respond(id json.RawMessage, result any) error {
	return c.writeJSON(map[string]any{"id": id, "result": result})
}

func (c *codexAppServerClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("app-server write: %w", err)
	}
	return nil
}

// isTerminalCodexNotification reports whether a notification ENDS a turn (or
// the process). These are load-bearing for the session lifecycle — losing one
// strands the turn's waitForTurnComplete forever, which wedges the workspace
// in "running" and queues every later message. They must be delivered with a
// blocking send.
func isTerminalCodexNotification(method string) bool {
	switch method {
	case "turn/completed", "turn/failed", "turn/aborted", "process/exited", "error":
		return true
	}
	return false
}

// codexMaxLineBytes caps one stdout JSONL line. codex embeds whole tool
// outputs in single notifications — an imagegen result alone is the full
// base64 image (~4/3 of the binary size), and prompts/screenshots ride in
// the same lines. 32MB keeps every legitimate image tool output parseable;
// lines over the cap are DROPPED with a warning, never fatal — losing one
// oversized item beats killing the stream.
const codexMaxLineBytes = 32 << 20

// errCodexLineOversize reports a line dropped for exceeding codexMaxLineBytes.
// The stream stays usable: the reader has already drained through the newline.
var errCodexLineOversize = errors.New("codex stdout line exceeds cap — dropped")

// readLineCapped reads one newline-terminated line without unbounded
// allocation, draining (and reporting) lines over cap.
func readLineCapped(r *bufio.Reader, cap int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			buf = append(buf, chunk...)
			if len(buf) > cap {
				// Drain through the terminating newline so the NEXT line stays
				// parseable, then report the drop.
				for err == bufio.ErrBufferFull {
					chunk, err = r.ReadSlice('\n')
				}
				return nil, errCodexLineOversize
			}
			continue
		}
		if len(buf) == 0 {
			return chunk, err
		}
		buf = append(buf, chunk...)
		return buf, err
	}
}

func (c *codexAppServerClient) readLoop(r io.Reader) {
	defer close(c.done)
	defer close(c.events)
	// NOTE: this used to be a bufio.Scanner with a 1MB line cap and no
	// scanner.Err() check. codex's oversized single-line notifications
	// (base64 image tool outputs) tripped "token too long", readLoop returned
	// SILENTLY, and the event loop declared the still-alive process dead —
	// which left the live process holding its thread-writer flock, wedged on a
	// full stdout pipe, poisoning every later thread/resume of that session
	// with "already has an active writer" (the team-edition crash loop).
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := readLineCapped(reader, codexMaxLineBytes)
		if errors.Is(err, errCodexLineOversize) {
			slog.Warn("codex app-server: dropped oversized stdout line", "cap", codexMaxLineBytes)
			continue
		}
		if len(line) > 0 {
			c.handleLine(line)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Warn("codex app-server: stdout read stopped", "err", err)
			}
			return
		}
	}
}

func (c *codexAppServerClient) handleLine(line []byte) {
	var envelope struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params json.RawMessage `json:"params,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error,omitempty"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil {
		return
	}
	if len(envelope.ID) > 0 && envelope.Method != "" {
		c.deliver(codexAppServerNotification{ID: envelope.ID, Method: envelope.Method, Params: envelope.Params})
		return
	}
	if len(envelope.ID) > 0 {
		var id int64
		if err := json.Unmarshal(envelope.ID, &id); err != nil {
			return
		}
		c.mu.Lock()
		ch := c.pending[id]
		c.mu.Unlock()
		if ch != nil {
			ch <- codexAppServerResponse{ID: id, Result: envelope.Result, Error: envelope.Error}
		}
		return
	}
	if envelope.Method != "" {
		c.deliver(codexAppServerNotification{Method: envelope.Method, Params: envelope.Params})
	}
}

// deliver hands one app-server notification to the session's event consumer.
// Terminal notifications use a BLOCKING send: dropping turn/completed strands
// the in-flight turn forever (the "Done never fires, everything queues"
// incident), so the reader backpressures instead. Lossy stream traffic
// (deltas) may still be shed under saturation — losing a delta only drops a
// few characters on screen.
func (c *codexAppServerClient) deliver(n codexAppServerNotification) {
	if isTerminalCodexNotification(n.Method) {
		select {
		case c.events <- n:
		case <-c.done:
		}
		return
	}
	select {
	case c.events <- n:
	default:
		// Shed under load. Deltas are cosmetic; anything else getting shed is
		// worth a warn so protocol drift shows up in the logs instead of
		// silently eating a turn's events.
		if n.Method != "item/agentMessage/delta" && n.Method != "agentMessage/delta" &&
			n.Method != "command/exec/outputDelta" && n.Method != "process/outputDelta" &&
			n.Method != "exec_command_output_delta" && n.Method != "command_output_delta" &&
			n.Method != "response.output_text.delta" {
			slog.Warn("codex app-server: events channel saturated — notification shed",
				"method", n.Method)
		}
	}
}
