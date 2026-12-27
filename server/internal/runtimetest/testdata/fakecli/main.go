// Command fakecli is a deterministic multi-protocol stand-in for the eight
// agent runtimes niuniu supports. It is selected by the basename it is invoked
// with (claude / codex / qwen / omp / goose / agent / dsh / niuniu-agent) and
// speaks each runtime's real stdio protocol so the full server + agentproxy +
// backend code paths are exercised without external credentials.
//
// Recording: every session_new / prompt event is appended as one JSON line to
// the file named by NIUNIU_FAKECLI_LOG (set by the runtime matrix tests).
//
// Prompt directives (matched literally in the prompt text):
//   - [[FAIL]]  end the turn with an error
//   - [[SLOW]]  wait ~1.2s before starting the turn (lets a test mutate Bot
//     context while the session's SendLoop is busy)
//   - [[AUTO_MEMORY]] (claude only) write a Claude auto-memory topic file under
//     $HOME/.claude/projects/<project-key>/memory/
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	emitMu sync.Mutex
	logMu  sync.Mutex
)

func main() {
	for _, a := range os.Args[1:] {
		if a == "--version" || a == "-v" || a == "version" {
			fmt.Printf("fake-%s 0.0.0\n", modeName())
			return
		}
		if a == "--help" || a == "-h" {
			fmt.Print("Usage: fake agent\n  --model X --output-format json --no-session-persistence\n  --disable-slash-commands --max-budget-usd 1 -p\n")
			return
		}
	}
	switch modeName() {
	case "claude":
		runClaude()
	case "codex":
		runCodex()
	case "qwen":
		runQwen()
	case "omp":
		runOMP()
	case "goose":
		runGoose()
	case "cursor", "dsh", "niuniu":
		runACP(modeName())
	default:
		fmt.Fprintf(os.Stderr, "fakecli: unknown mode %q (argv0=%s)\n", modeName(), os.Args[0])
		os.Exit(2)
	}
}

func modeName() string {
	switch base := filepath.Base(os.Args[0]); base {
	case "claude", "codex", "qwen", "omp", "goose", "dsh", "niuniu-agent":
		if base == "niuniu-agent" {
			return "niuniu"
		}
		return base
	case "agent", "cursor", "cursor-agent":
		return "cursor"
	}
	if m := strings.TrimSpace(os.Getenv("FAKECLI_MODE")); m != "" {
		return m
	}
	return "unknown"
}

func record(event string, fields map[string]any) {
	path := os.Getenv("NIUNIU_FAKECLI_LOG")
	if path == "" {
		return
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["event"] = event
	fields["cli"] = modeName()
	fields["pid"] = os.Getpid()
	if _, ok := fields["cwd"]; !ok {
		if cwd, err := os.Getwd(); err == nil {
			fields["cwd"] = cwd
		}
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return
	}
	logMu.Lock()
	defer logMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func newWriter(w io.Writer) func(any) {
	bw := bufio.NewWriter(w)
	return func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		emitMu.Lock()
		defer emitMu.Unlock()
		_, _ = bw.Write(b)
		_ = bw.WriteByte('\n')
		_ = bw.Flush()
	}
}

func replyFor(mode, prompt string) string {
	reply := "FAKE_" + strings.ToUpper(mode) + "_REPLY ok"
	lower := strings.ToLower(prompt)
	if strings.Contains(prompt, "以后") || strings.Contains(prompt, "记住") || strings.Contains(lower, "remember") {
		reply += "。结论：已记住本次约定，以后按此执行。"
	}
	return reply
}

func isFail(p string) bool { return strings.Contains(p, "[[FAIL]]") }
func isSlow(p string) bool { return strings.Contains(p, "[[SLOW]]") }

func slowDelay() {
	ms := 1200
	if raw := strings.TrimSpace(os.Getenv("FAKECLI_SLOW_MS")); raw != "" {
		var v int
		if _, err := fmt.Sscanf(raw, "%d", &v); err == nil && v > 0 {
			ms = v
		}
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func strField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func textFromBlocks(v any) string {
	arr, ok := v.([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, item := range arr {
		block := asMap(item)
		if block == nil {
			continue
		}
		if t := strField(block, "text"); t != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(t)
		}
	}
	return sb.String()
}

// --- claude: long-running stream-json -------------------------------------

func runClaude() {
	emit := newWriter(os.Stdout)
	sid := "fake-claude-sess-1"
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var msg struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Type != "user" {
			continue
		}
		prompt := ""
		var s string
		if json.Unmarshal(msg.Message.Content, &s) == nil {
			prompt = s
		} else {
			var blocks []map[string]any
			if json.Unmarshal(msg.Message.Content, &blocks) == nil {
				for _, b := range blocks {
					if t := strField(b, "text"); t != "" {
						prompt += t
					}
				}
			}
		}
		record("prompt", map[string]any{"text": prompt, "session": sid, "args": os.Args})
		if isSlow(prompt) {
			slowDelay()
		}
		if strings.Contains(prompt, "[[AUTO_MEMORY]]") {
			writeClaudeAutoMemory(prompt)
		}
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
		if isFail(prompt) {
			emit(map[string]any{
				"type": "result", "subtype": "error_during_execution", "is_error": true,
				"result": "fake claude failure", "session_id": sid,
			})
			continue
		}
		reply := replyFor("claude", prompt)
		emit(map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"role":    "assistant",
				"content": []any{map[string]any{"type": "text", "text": reply}},
				"usage":   map[string]any{"input_tokens": 5, "output_tokens": 5},
			},
		})
		emit(map[string]any{
			"type": "result", "subtype": "success", "is_error": false, "result": reply,
			"session_id": sid, "total_cost_usd": 0.001, "num_turns": 1, "duration_ms": 5,
			"usage": map[string]any{"input_tokens": 5, "output_tokens": 5},
		})
	}
}

func claudeProjectKey(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	var b strings.Builder
	for _, r := range cleaned {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	return b.String()
}

func writeClaudeAutoMemory(prompt string) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	cwd, _ := os.Getwd()
	dir := filepath.Join(home, ".claude", "projects", claudeProjectKey(cwd), "memory")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	name := "auto-feedback.md"
	content := "---\nname: Auto feedback\ndescription: CLAUDE-AUTO-MEMORY-MARKER\ntype: feedback\n---\n\nClaude auto-memory: always run smoke tests before release.\n"
	if strings.Contains(prompt, "[[AUTO_MEMORY_V2]]") {
		name = "auto-feedback-v2.md"
		content = "---\nname: Auto feedback v2\ndescription: CLAUDE-AUTO-MEMORY-V2\ntype: feedback\n---\n\nClaude auto-memory v2 body.\n"
	}
	_ = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}

// --- qwen: one-shot stream-json -------------------------------------------

func runQwen() {
	emit := newWriter(os.Stdout)
	raw, _ := io.ReadAll(os.Stdin)
	prompt := string(raw)
	sid := "fake-qwen-sess-1"
	record("prompt", map[string]any{"text": prompt, "session": sid, "args": os.Args})
	if isSlow(prompt) {
		slowDelay()
	}
	emit(map[string]any{"type": "system", "subtype": "session_start", "session_id": sid})
	if isFail(prompt) {
		emit(map[string]any{"type": "result", "subtype": "error", "is_error": true, "result": "fake qwen failure", "session_id": sid})
		return
	}
	reply := replyFor("qwen", prompt)
	emit(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": reply}},
			"usage":   map[string]any{"input_tokens": 5, "output_tokens": 5},
		},
	})
	emit(map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "result": reply,
		"session_id": sid, "total_cost_usd": 0.001, "num_turns": 1, "duration_ms": 5,
		"usage": map[string]any{"input_tokens": 5, "output_tokens": 5},
	})
}

// --- codex: app-server JSON-RPC -------------------------------------------

func runCodex() {
	if !containsArg(os.Args, "app-server") {
		// Fallback for probe/other invocations.
		fmt.Println("fake-codex 0.0.0")
		return
	}
	emit := newWriter(os.Stdout)
	threadID := "fake-codex-thread-1"
	lastCwd := ""
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.Method == "" {
			continue
		}
		id := append(json.RawMessage(nil), req.ID...)
		respond := func(result any) {
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		}
		switch req.Method {
		case "initialize":
			record("initialize", map[string]any{"args": os.Args})
			respond(map[string]any{"userAgent": "fake-codex", "codexHome": "", "platformFamily": "unix", "platformOs": "linux"})
		case "thread/start", "thread/resume":
			cwd := strField(req.Params, "cwd")
			if cwd != "" {
				lastCwd = cwd
			}
			record("session_new", map[string]any{"cwd": cwd, "args": os.Args, "mcp_config_args": configArgsFrom(os.Args)})
			respond(map[string]any{
				"thread": map[string]any{
					"id": threadID, "sessionId": threadID, "cwd": cwd,
					"status": map[string]any{"type": "idle"},
				},
				"model": strField(req.Params, "model"), "cwd": cwd,
			})
		case "turn/start":
			cwd := strField(req.Params, "cwd")
			if cwd == "" {
				cwd = lastCwd
			}
			prompt := ""
			if input, ok := req.Params["input"].([]any); ok {
				for _, item := range input {
					if t := strField(asMap(item), "text"); t != "" {
						prompt += t
					}
				}
			}
			record("prompt", map[string]any{"text": prompt, "cwd": cwd, "session": threadID})
			respond(map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})
			go func(prompt string) {
				if isSlow(prompt) {
					slowDelay()
				}
				if isFail(prompt) {
					emit(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
						"turn": map[string]any{"status": "failed", "error": map[string]any{"message": "fake codex failure"}},
					}})
					return
				}
				reply := replyFor("codex", prompt)
				emit(map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{
					"item": map[string]any{"type": "agentMessage", "id": "msg_1", "text": reply},
				}})
				emit(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{
					"turn": map[string]any{"status": "completed", "durationMs": 5},
				}})
			}(prompt)
		default:
			// approve/decline and other client requests: empty OK.
			respond(map[string]any{})
		}
	}
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func configArgsFrom(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--config" && i+1 < len(args) {
			out = append(out, args[i+1])
			i++
		}
	}
	return out
}

// --- omp: NDJSON RPC -------------------------------------------------------

func runOMP() {
	emit := newWriter(os.Stdout)
	sid := fmt.Sprintf("fake-omp-sess-%d", os.Getpid())
	emit(map[string]any{"type": "ready", "protocolVersion": 1, "supportedProtocolVersions": []int{1, 2}})
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var cmd struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &cmd) != nil {
			continue
		}
		switch cmd.Type {
		case "get_state":
			emit(map[string]any{"id": cmd.ID, "type": "response", "command": "get_state", "success": true,
				"data": map[string]any{"sessionId": sid, "sessionFile": "/tmp/" + sid + ".jsonl"}})
		case "prompt":
			prompt := cmd.Message
			record("prompt", map[string]any{"text": prompt, "session": sid, "args": os.Args})
			if isFail(prompt) {
				emit(map[string]any{"id": cmd.ID, "type": "response", "command": "prompt", "success": false, "error": "fake omp failure"})
				continue
			}
			emit(map[string]any{"id": cmd.ID, "type": "response", "command": "prompt", "success": true, "data": map[string]any{"agentInvoked": true}})
			if isSlow(prompt) {
				slowDelay()
			}
			reply := replyFor("omp", prompt)
			emit(map[string]any{"type": "agent_start"})
			emit(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": reply}})
			emit(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "content": reply}})
			emit(map[string]any{"type": "agent_end", "isTerminal": true, "telemetry": map[string]any{
				"costUsd": 0.001, "numTurns": 1, "durationMs": 5, "inputTokens": 5, "outputTokens": 5,
			}})
		case "abort":
			emit(map[string]any{"id": cmd.ID, "type": "response", "command": "abort", "success": true})
		}
	}
}

// --- goose: ACP variant ----------------------------------------------------

func runGoose() {
	emit := newWriter(os.Stdout)
	sid := fmt.Sprintf("fake-goose-sess-%d", os.Getpid())
	loadSession := os.Getenv("FAKECLI_GOOSE_LOAD_SESSION") == "1"
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.Method == "" {
			continue
		}
		id := append(json.RawMessage(nil), req.ID...)
		respond := func(result any) {
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		}
		respondErr := func(msg string) {
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": msg}})
		}
		switch req.Method {
		case "initialize":
			respond(map[string]any{"protocolVersion": "v1", "agentCapabilities": map[string]any{"loadSession": loadSession}})
		case "session/new":
			record("session_new", map[string]any{
				"cwd":  strField(req.Params, "cwd"),
				"mcp":  req.Params["mcpServers"],
				"args": os.Args,
			})
			respond(map[string]any{"sessionId": sid})
		case "session/load":
			if !loadSession {
				respondErr("session/load unsupported")
				continue
			}
			requested := strField(req.Params, "sessionId")
			if requested != "" {
				sid = requested
			}
			record("session_new", map[string]any{
				"cwd":     strField(req.Params, "cwd"),
				"mcp":     req.Params["mcpServers"],
				"args":    os.Args,
				"session": sid,
				"resumed": true,
			})
			respond(map[string]any{"sessionId": sid})
		case "session/prompt":
			prompt := textFromBlocks(req.Params["prompt"])
			record("prompt", map[string]any{"text": prompt, "session": sid, "args": os.Args})
			if isSlow(prompt) {
				slowDelay()
			}
			if isFail(prompt) {
				respondErr("fake goose failure")
				continue
			}
			respond(map[string]any{"sessionId": sid, "turnId": "turn_1"})
			reply := replyFor("goose", prompt)
			emit(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"update": map[string]any{
					"sessionId": sid, "turnId": "turn_1", "status": "running",
					"events": []any{
						map[string]any{"type": "content_update", "content": map[string]any{"type": "text", "text": reply}},
						map[string]any{"type": "usage_update", "usage": map[string]any{"costUsd": 0.001, "inputTokens": 5, "outputTokens": 5}},
					},
				},
			}})
			emit(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"update": map[string]any{
					"sessionId": sid, "turnId": "turn_1", "status": "completed",
					"events": []any{map[string]any{"type": "status_update", "status": "completed"}},
				},
			}})
		case "session/reply", "session/cancel", "session/close":
			respond(map[string]any{})
		default:
			respond(map[string]any{})
		}
	}
}

// --- standard ACP: cursor / dsh / niuniu ----------------------------------

func dshConfigOptions() []any {
	route := strings.TrimSpace(os.Getenv("FAKECLI_DSH_ROUTE"))
	if route == "" {
		route = "fake-route"
	}
	model := strings.TrimSpace(os.Getenv("FAKECLI_DSH_MODEL"))
	if model == "" {
		model = "fake-model"
	}
	value, _ := json.Marshal([]string{route, model})
	return []any{
		map[string]any{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": string(value),
			"options": []any{
				map[string]any{"group": route, "name": route, "options": []any{
					map[string]any{"value": string(value), "name": model},
				}},
			},
		},
		map[string]any{
			"id": "reasoning_effort", "name": "Reasoning effort", "category": "thought_level", "type": "select",
			"currentValue": "off",
			"options": []any{
				map[string]any{"value": "off", "name": "Off"},
				map[string]any{"value": "high", "name": "High"},
			},
		},
	}
}

func runACP(mode string) {
	emit := newWriter(os.Stdout)
	sid := fmt.Sprintf("fake-%s-sess-%d", mode, os.Getpid())
	lastCwd := ""
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.Method == "" {
			continue
		}
		id := append(json.RawMessage(nil), req.ID...)
		respond := func(result any) {
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		}
		respondErr := func(msg string) {
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": msg}})
		}
		switch req.Method {
		case "initialize":
			res := map[string]any{"protocolVersion": 1}
			if mode == "cursor" {
				res["authMethods"] = []any{map[string]any{"id": "cursor_login"}}
			}
			respond(res)
		case "authenticate":
			respond(map[string]any{})
		case "session/new":
			cwd := strField(req.Params, "cwd")
			if cwd != "" {
				lastCwd = cwd
			}
			record("session_new", map[string]any{
				"cwd": cwd, "mcp": req.Params["mcpServers"], "args": os.Args,
			})
			res := map[string]any{"sessionId": sid}
			if mode == "dsh" {
				res["configOptions"] = dshConfigOptions()
			}
			respond(res)
		case "session/resume":
			cwd := strField(req.Params, "cwd")
			if cwd != "" {
				lastCwd = cwd
			}
			record("session_new", map[string]any{"cwd": cwd, "mcp": req.Params["mcpServers"], "args": os.Args, "resumed": true})
			res := map[string]any{"sessionId": sid}
			if mode == "dsh" {
				res["configOptions"] = dshConfigOptions()
			}
			respond(res)
		case "session/list":
			cwd := strField(req.Params, "cwd")
			if cwd == "" {
				cwd = lastCwd
			}
			respond(map[string]any{"sessions": []any{map[string]any{"sessionId": sid, "cwd": cwd}}})
		case "session/set_config_option":
			record("set_config_option", map[string]any{"config_id": strField(req.Params, "configId"), "value": strField(req.Params, "value")})
			if mode == "dsh" {
				respond(map[string]any{"configOptions": dshConfigOptions()})
			} else {
				respond(map[string]any{})
			}
		case "session/close":
			respond(map[string]any{})
		case "session/prompt":
			prompt := textFromBlocks(req.Params["prompt"])
			cwd := lastCwd
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			record("prompt", map[string]any{"text": prompt, "cwd": cwd, "session": sid, "args": os.Args})
			if isFail(prompt) {
				respondErr("fake " + mode + " failure")
				continue
			}
			go func(id json.RawMessage) {
				if isSlow(prompt) {
					slowDelay()
				}
				reply := replyFor(mode, prompt)
				emit(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": reply},
					},
				}})
				emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
			}(id)
		default:
			respond(map[string]any{})
		}
	}
}
