package runtimetest

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/config"
	"github.com/niuniu-dev/niuniu/internal/consent"
	"github.com/niuniu-dev/niuniu/internal/event"
	"github.com/niuniu-dev/niuniu/internal/server"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/pelletier/go-toml/v2"
)

var (
	fakeDir          string
	mcpBinPath       string
	realAgentBinPath string
)

func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	serverRoot := filepath.Join(wd, "..", "..")
	repoRoot := filepath.Join(wd, "..", "..", "..")
	dir, err := os.MkdirTemp("", "niuniu-runtimetest-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	fakeDir = dir

	// Build the multi-protocol fake CLI binary and expose it under each
	// runtime's real executable name.
	fakeBin := filepath.Join(dir, "fakecli")
	build := exec.Command("go", "build", "-o", fakeBin, "./testdata/fakecli")
	build.Dir = wd
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build fakecli: %v\n%s\n", err, out)
		os.Exit(1)
	}
	for _, name := range []string{"claude", "codex", "qwen", "omp", "goose", "agent", "dsh", "niuniu-agent"} {
		if err := os.Symlink(fakeBin, filepath.Join(dir, name)); err != nil {
			fmt.Fprintf(os.Stderr, "symlink %s: %v\n", name, err)
			os.Exit(1)
		}
	}

	// Build the real niuniu-mcp binary (used by the generated .mcp.json and by
	// the MCP client verification step).
	mcpBinPath = filepath.Join(dir, "niuniu-mcp")
	buildMCP := exec.Command("go", "build", "-o", mcpBinPath, "./cmd/niuniu-mcp")
	buildMCP.Dir = serverRoot
	if out, err := buildMCP.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build niuniu-mcp: %v\n%s\n", err, out)
		os.Exit(1)
	}

	// Build the real niuniu-agent binary from the sibling agent/ module for the
	// real-binary end-to-end test.
	realAgentBinPath = filepath.Join(dir, "niuniu-agent-real")
	buildAgent := exec.Command("go", "build", "-o", realAgentBinPath, "./cmd/niuniu-agent")
	buildAgent.Dir = filepath.Join(repoRoot, "agent")
	if out, err := buildAgent.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build niuniu-agent: %v\n%s\n", err, out)
		os.Exit(1)
	}

	os.Exit(m.Run())
}

type matrixOptions struct {
	commandOverrides map[string]string // cli_type -> command path
	extraEnv         map[string]string
}

type matrixEnv struct {
	t       *testing.T
	srv     *server.Server
	db      *sql.DB
	q       *store.Queries
	cfg     *config.Config
	baseURL string
	fakeLog string
	homeDir string
}

var allCLITypes = []string{"claude", "codex", "qwen", "omp", "goose", "cursor", "niuniu", "dsh"}

func newMatrixEnv(t *testing.T, opts matrixOptions) *matrixEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutil.ForceFileKeyringBackend(t)

	db := testutil.SetupTestDB(t)
	// Every test acts as the personal-edition owner user:1, who must have
	// accepted the privacy agreement before /api writes and /mcp tool calls are
	// allowed through the consent gate.
	if _, err := db.Exec(`INSERT INTO user_consents (user_id, version) VALUES (1, ?)`, consent.CurrentVersion); err != nil {
		t.Fatalf("seed user consent: %v", err)
	}
	t.Setenv("PATH", fakeDir+":"+os.Getenv("PATH"))
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	fakeLog := filepath.Join(t.TempDir(), "fakecli.jsonl")
	t.Setenv("NIUNIU_FAKECLI_LOG", fakeLog)
	for k, v := range opts.extraEnv {
		t.Setenv(k, v)
	}

	cmd := func(name string) string {
		if opts.commandOverrides != nil {
			if c, ok := opts.commandOverrides[name]; ok {
				return c
			}
		}
		return filepath.Join(fakeDir, name)
	}
	cfg := &config.Config{
		Server:    config.ServerConfig{Port: 0, Host: "127.0.0.1"},
		Storage:   config.StorageConfig{Driver: "sqlite"},
		Workspace: config.WorkspaceConfig{BaseDir: t.TempDir()},
		DataDir:   t.TempDir(),
		Agent: config.AgentConfig{
			ClaudeCode:     config.ClaudeCodeConfig{Command: cmd("claude")},
			CodexCli:       config.CodexCliConfig{Command: cmd("codex")},
			QwenCli:        config.QwenCliConfig{Command: cmd("qwen")},
			OmpCli:         config.OmpCliConfig{Command: cmd("omp")},
			GooseCli:       config.GooseCliConfig{Command: cmd("goose")},
			CursorCli:      config.CursorCliConfig{Command: cmd("agent")},
			NiuniuAgentCli: config.NiuniuAgentCliConfig{Command: cmd("niuniu-agent")},
			DshCli:         config.DshCliConfig{Command: cmd("dsh"), Args: []string{"--profile", "acp"}},
		},
	}
	srv := server.New(cfg, db, nil)
	ts := httptest.NewServer(srv.Engine())
	t.Cleanup(ts.Close)
	// Stop live agent sessions/child CLIs BEFORE the temp workspace dirs are
	// removed (cleanups run LIFO; those dirs were registered earlier). Otherwise
	// a lingering long-lived CLI/MCP child can write into the workspace during
	// TempDir RemoveAll and fail cleanup with "directory not empty".
	t.Cleanup(func() {
		q := store.New(db)
		if rows, err := q.ListWorkspaces(context.Background()); err == nil {
			for _, ws := range rows {
				req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/session", ws.ID), nil)
				rec := httptest.NewRecorder()
				srv.Engine().ServeHTTP(rec, req)
			}
		}
		srv.Shutdown()
		time.Sleep(250 * time.Millisecond)
	})

	// The generated MCP configs point at the live loopback port via server.lock.
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	lockBytes, _ := json.Marshal(map[string]string{"addr": ts.Listener.Addr().String()})
	if err := os.WriteFile(filepath.Join(cfg.DataDir, "server.lock"), lockBytes, 0o600); err != nil {
		t.Fatalf("write server.lock: %v", err)
	}

	return &matrixEnv{
		t:       t,
		srv:     srv,
		db:      db,
		q:       store.New(db),
		cfg:     cfg,
		baseURL: ts.URL,
		fakeLog: fakeLog,
		homeDir: homeDir,
	}
}

func (e *matrixEnv) do(method, path, body string) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.srv.Engine().ServeHTTP(w, req)
	return w
}

func (e *matrixEnv) mustJSON(method, path, body string, wantStatus int) []byte {
	e.t.Helper()
	w := e.do(method, path, body)
	if w.Code != wantStatus {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, w.Code, wantStatus, w.Body.String())
	}
	return w.Body.Bytes()
}

func (e *matrixEnv) createProject(name string) store.Project {
	e.t.Helper()
	p, err := e.q.CreateProject(context.Background(), store.CreateProjectParams{
		Name: name, OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		e.t.Fatalf("CreateProject: %v", err)
	}
	return p
}

func (e *matrixEnv) createBot(cliType string, providerID int64) api.BotResponse {
	e.t.Helper()
	project := e.createProject("proj-" + cliType)
	settings := map[string]any{
		"cli_type":       cliType,
		"soul_core":      "SOUL-CORE-" + cliType,
		"soul_learned":   "SOUL-LEARNED-" + cliType,
		"working_policy": "POLICY-" + cliType,
		"language":       "en",
		"allowed_tools":  []string{"bot_memory_write", "bot_memory_search"},
	}
	if providerID > 0 {
		settings["env_provider_id"] = providerID
	}
	rawSettings, _ := json.Marshal(settings)
	body, _ := json.Marshal(map[string]any{
		"owner":              map[string]any{"type": "user", "id": 1},
		"name":               "bot-" + cliType,
		"default_project_id": project.ID,
		"project_ids":        []int64{project.ID},
		"settings":           json.RawMessage(rawSettings),
	})
	data := e.mustJSON(http.MethodPost, "/api/bots?owner=user:1", string(body), http.StatusCreated)
	var bot api.BotResponse
	if err := json.Unmarshal(data, &bot); err != nil {
		e.t.Fatalf("decode bot: %v", err)
	}
	if bot.MainWorkspaceID == nil {
		e.t.Fatalf("bot %d created without main workspace", bot.ID)
	}
	return bot
}

func (e *matrixEnv) createTask(botID int64, projectID int64, cliType string) api.BotTaskResponse {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{
		"task_type":  "agent",
		"title":      "task-" + cliType,
		"project_id": projectID,
		"source":     "bot",
		"source_ref": "main:matrix",
		"metadata":   map[string]any{"description": "TASK-DESC-" + cliType},
	})
	data := e.mustJSON(http.MethodPost, fmt.Sprintf("/api/bots/%d/tasks?owner=user:1", botID), string(body), http.StatusCreated)
	var task api.BotTaskResponse
	if err := json.Unmarshal(data, &task); err != nil {
		e.t.Fatalf("decode task: %v", err)
	}
	if task.WorkspaceID == nil {
		e.t.Fatalf("task %d created without workspace", task.ID)
	}
	return task
}

func (e *matrixEnv) writeMemory(botID int64, payload map[string]any) api.BotMemoryResponse {
	e.t.Helper()
	body, _ := json.Marshal(payload)
	data := e.mustJSON(http.MethodPost, fmt.Sprintf("/api/bots/%d/memories?owner=user:1", botID), string(body), http.StatusCreated)
	var resp api.BotMemoryWriteResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		e.t.Fatalf("decode memory write: %v", err)
	}
	return resp.Memory
}

func (e *matrixEnv) listMemories(botID int64) []api.BotMemoryResponse {
	e.t.Helper()
	w := e.do(http.MethodGet, fmt.Sprintf("/api/bots/%d/memories?owner=user:1&limit=200", botID), "")
	if w.Code != http.StatusOK {
		e.t.Fatalf("list memories: %d: %s", w.Code, w.Body.String())
	}
	var rows []api.BotMemoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		e.t.Fatalf("decode memories: %v", err)
	}
	return rows
}

func (e *matrixEnv) waitForMemory(botID int64, timeout time.Duration, match func(api.BotMemoryResponse) bool) api.BotMemoryResponse {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, m := range e.listMemories(botID) {
			if match(m) {
				return m
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for matching Bot memory; current=%+v", e.listMemories(botID))
	return api.BotMemoryResponse{}
}

func (e *matrixEnv) createEnvAccount(name, apiKey string) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{
		"owner":   map[string]any{"type": "user", "id": 1},
		"name":    name,
		"api_key": apiKey,
	})
	e.mustJSON(http.MethodPost, "/api/env-accounts?owner=user:1", string(body), http.StatusCreated)
}

func (e *matrixEnv) createEnvProvider(name string, baseURLs map[string]string, model, apiKey string) api.EnvProviderResponse {
	e.t.Helper()
	body, _ := json.Marshal(map[string]any{
		"owner":     map[string]any{"type": "user", "id": 1},
		"name":      name,
		"base_urls": baseURLs,
		"model":     model,
		"api_key":   apiKey,
	})
	data := e.mustJSON(http.MethodPost, "/api/env-providers?owner=user:1", string(body), http.StatusCreated)
	var p api.EnvProviderResponse
	if err := json.Unmarshal(data, &p); err != nil {
		e.t.Fatalf("decode provider: %v", err)
	}
	return p
}

// --- fake CLI record log -----------------------------------------------------

type fakeRecord struct {
	Event         string          `json:"event"`
	CLI           string          `json:"cli"`
	Cwd           string          `json:"cwd"`
	Text          string          `json:"text"`
	Session       string          `json:"session"`
	Args          []string        `json:"args"`
	MCP           json.RawMessage `json:"mcp"`
	MCPConfigArgs []string        `json:"mcp_config_args"`
	ConfigID      string          `json:"config_id"`
	Value         string          `json:"value"`
	Resumed       bool            `json:"resumed"`
}

func (e *matrixEnv) records() []fakeRecord {
	e.t.Helper()
	f, err := os.Open(e.fakeLog)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		e.t.Fatalf("open fake log: %v", err)
	}
	defer f.Close()
	var out []fakeRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r fakeRecord
		if json.Unmarshal([]byte(line), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

func (e *matrixEnv) waitForRecord(timeout time.Duration, match func(fakeRecord) bool) fakeRecord {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, r := range e.records() {
			if match(r) {
				return r
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for fake record; records=%+v", e.records())
	return fakeRecord{}
}

func (e *matrixEnv) promptRecordsFor(cwd string) []fakeRecord {
	var out []fakeRecord
	for _, r := range e.records() {
		if r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(cwd) {
			out = append(out, r)
		}
	}
	return out
}

// --- agent turn helpers ------------------------------------------------------

func (e *matrixEnv) sendMessage(wsID int64, content string) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"content": content})
	e.mustJSON(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/messages", wsID), string(body), http.StatusAccepted)
}

// subscribeEvents subscribes before sending so no early event can be missed.
func (e *matrixEnv) subscribeEvents() chan event.OutputEvent {
	return e.srv.EventBus().Subscribe()
}

func (e *matrixEnv) waitEvent(ch chan event.OutputEvent, wsID int64, wantFailed bool, timeout time.Duration) event.OutputEvent {
	e.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.WorkspaceId != wsID {
				continue
			}
			if ev.Type == event.EventAgentDone && !wantFailed {
				return ev
			}
			if ev.Type == event.EventAgentFailed && wantFailed {
				return ev
			}
		case <-deadline:
			e.t.Fatalf("timed out waiting for agent event (ws=%d failed=%v)", wsID, wantFailed)
		}
	}
}

func (e *matrixEnv) sendAndWait(wsID int64, content string, wantFailed bool) event.OutputEvent {
	e.t.Helper()
	ch := e.subscribeEvents()
	defer e.srv.EventBus().Unsubscribe(ch)
	e.sendMessage(wsID, content)
	ev := e.waitEvent(ch, wsID, wantFailed, 30*time.Second)
	// agent_done is published inside finalizeSendLoopTurn before the loop's
	// running flag is cleared in its defer; wait for the session to report idle
	// so the next send cannot race into a dying loop's queue.
	e.waitSessionIdle(wsID)
	return ev
}

// --- instruction file helpers ------------------------------------------------

func instructionFileFor(cliType string) string {
	switch cliType {
	case "codex", "cursor", "niuniu", "dsh":
		return "AGENTS.md"
	case "qwen":
		return "QWEN.md"
	case "omp":
		return "OMP.md"
	case "goose":
		return "GOOSE.md"
	default:
		return "CLAUDE.md"
	}
}

func readFileContains(t *testing.T, path string, wants ...string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("%s missing %q:\n%s", path, want, text)
		}
	}
	return text
}

func readFileNotContains(t *testing.T, path string, rejects ...string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := string(data)
	for _, reject := range rejects {
		if strings.Contains(text, reject) {
			t.Fatalf("%s unexpectedly contains %q:\n%s", path, reject, text)
		}
	}
	return text
}

// --- MCP entry extraction + client helpers ----------------------------------

type mcpEntry struct {
	Command string
	Args    []string
	Env     map[string]string
}

func parseJSONMCPServerFile(t *testing.T, path string) mcpEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read MCP config %s: %v", path, err)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	entry, ok := doc.MCPServers["niuniu"]
	if !ok {
		t.Fatalf("%s has no mcpServers.niuniu: %s", path, raw)
	}
	return mcpEntry{Command: entry.Command, Args: entry.Args, Env: entry.Env}
}

func parseCodexConfigToml(t *testing.T, path string) mcpEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	niuniu, _ := servers["niuniu"].(map[string]any)
	if niuniu == nil {
		t.Fatalf("%s has no mcp_servers.niuniu: %s", path, raw)
	}
	out := mcpEntry{Command: strAny(niuniu["command"])}
	if args, ok := niuniu["args"].([]any); ok {
		for _, a := range args {
			out.Args = append(out.Args, strAny(a))
		}
	}
	if env, ok := niuniu["env"].(map[string]any); ok {
		out.Env = map[string]string{}
		for k, v := range env {
			out.Env[k] = strAny(v)
		}
	}
	return out
}

func strAny(v any) string {
	s, _ := v.(string)
	return s
}

func (e *matrixEnv) mcpEntryFromACPSession(wsPath string) mcpEntry {
	e.t.Helper()
	rec := e.waitForRecord(10*time.Second, func(r fakeRecord) bool {
		return r.Event == "session_new" && filepath.Clean(r.Cwd) == filepath.Clean(wsPath) && len(r.MCP) > 0
	})
	var servers []map[string]any
	if err := json.Unmarshal(rec.MCP, &servers); err != nil {
		e.t.Fatalf("decode mcpServers: %v (%s)", err, rec.MCP)
	}
	for _, s := range servers {
		if strAny(s["name"]) != "niuniu" {
			continue
		}
		out := mcpEntry{Env: map[string]string{}}
		if cfgMap, ok := s["config"].(map[string]any); ok { // goose shape
			out.Command = strAny(cfgMap["command"])
			if args, ok := cfgMap["args"].([]any); ok {
				for _, a := range args {
					out.Args = append(out.Args, strAny(a))
				}
			}
			if env, ok := cfgMap["env"].(map[string]any); ok {
				for k, v := range env {
					out.Env[k] = strAny(v)
				}
			}
			return out
		}
		out.Command = strAny(s["command"])
		if args, ok := s["args"].([]any); ok {
			for _, a := range args {
				out.Args = append(out.Args, strAny(a))
			}
		}
		if envArr, ok := s["env"].([]any); ok { // cursor/dsh shape
			for _, item := range envArr {
				m, _ := item.(map[string]any)
				out.Env[strAny(m["name"])] = strAny(m["value"])
			}
		}
		if env, ok := s["env"].(map[string]any); ok {
			for k, v := range env {
				out.Env[k] = strAny(v)
			}
		}
		return out
	}
	e.t.Fatalf("niuniu MCP server missing from ACP session/new mcpServers: %s", rec.MCP)
	return mcpEntry{}
}

func (e *matrixEnv) extractMCPEntry(cliType string, wsID int64, wsPath string) mcpEntry {
	e.t.Helper()
	switch cliType {
	case "claude":
		entry := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".mcp.json"))
		// Claude's spawn also backfills .claude/settings.json with managed hooks.
		readFileContains(e.t, filepath.Join(wsPath, ".claude", "settings.json"), "hooks")
		return entry
	case "qwen":
		entry := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".mcp.json"))
		local := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".qwen", "settings.local.json"))
		if strings.Join(local.Args, "\x00") != strings.Join(entry.Args, "\x00") {
			e.t.Fatalf("qwen settings.local.json args differ from .mcp.json: %v vs %v", local.Args, entry.Args)
		}
		return entry
	case "omp":
		entry := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".mcp.json"))
		ompEntry := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".omp", "mcp.json"))
		if strings.Join(ompEntry.Args, "\x00") != strings.Join(entry.Args, "\x00") {
			e.t.Fatalf("omp .omp/mcp.json args differ from .mcp.json: %v vs %v", ompEntry.Args, entry.Args)
		}
		return entry
	case "codex":
		entry := parseCodexConfigToml(e.t, filepath.Join(wsPath, ".codex", "config.toml"))
		// app-server also receives the same server via -c config overrides.
		rec := e.waitForRecord(10*time.Second, func(r fakeRecord) bool {
			return r.Event == "session_new" && filepath.Clean(r.Cwd) == filepath.Clean(wsPath) && len(r.MCPConfigArgs) > 0
		})
		joined := strings.Join(rec.MCPConfigArgs, "\n")
		for _, want := range []string{"mcp_servers.niuniu.command=", "mcp_servers.niuniu.args=", "NIUNIU_MCP_TOKEN="} {
			if !strings.Contains(joined, want) {
				e.t.Fatalf("codex app-server -c config args missing %q: %v", want, rec.MCPConfigArgs)
			}
		}
		return entry
	case "goose", "cursor", "dsh":
		return e.mcpEntryFromACPSession(wsPath)
	case "niuniu":
		entry := parseJSONMCPServerFile(e.t, filepath.Join(wsPath, ".mcp.json"))
		readFileContains(e.t, filepath.Join(wsPath, ".niuniu-agent", "inject.md"), "niuniu-mcp 工具族")
		return entry
	}
	e.t.Fatalf("unknown cli_type %q", cliType)
	return mcpEntry{}
}

func validateMCPEntry(t *testing.T, entry mcpEntry, wsID int64, apiBase string) {
	t.Helper()
	if entry.Command == "" {
		t.Fatalf("mcp entry has empty command: %+v", entry)
	}
	joined := strings.Join(entry.Args, " ")
	if !strings.Contains(joined, "--workspace-id "+fmt.Sprintf("%d", wsID)) {
		t.Fatalf("mcp args missing --workspace-id %d: %v", wsID, entry.Args)
	}
	if !strings.Contains(joined, "--api-base "+apiBase) {
		t.Fatalf("mcp args missing --api-base %s: %v", apiBase, entry.Args)
	}
	if entry.Env["NIUNIU_MCP_TOKEN"] == "" {
		t.Fatalf("mcp entry missing NIUNIU_MCP_TOKEN: %+v", entry)
	}
}

func mcpEnvSlice(entry mcpEntry) []string {
	env := append([]string{}, os.Environ()...)
	for k, v := range entry.Env {
		env = append(env, k+"="+v)
	}
	return env
}

func startMCPClient(t *testing.T, entry mcpEntry) *client.Client {
	t.Helper()
	c, err := client.NewStdioMCPClient(entry.Command, mcpEnvSlice(entry), entry.Args...)
	if err != nil {
		t.Fatalf("start niuniu-mcp: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := mcp.InitializeRequest{}
	req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	req.Params.ClientInfo = mcp.Implementation{Name: "niuniu-runtime-matrix", Version: "0.1.0"}
	if _, err := c.Initialize(ctx, req); err != nil {
		t.Fatalf("mcp initialize: %v", err)
	}
	return c
}

func callTool(c *client.Client, ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args
	return c.CallTool(ctx, req)
}

func toolResultText(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := mcp.AsTextContent(c); ok && tc != nil {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func mintMCPToken(t *testing.T, q *store.Queries, workspaceID int64) string {
	t.Helper()
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	rawStr := base64.RawURLEncoding.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(rawStr))
	hashStr := base64.RawURLEncoding.EncodeToString(hash[:])
	if err := q.CreateMCPSessionToken(context.Background(), store.CreateMCPSessionTokenParams{
		WorkspaceID: workspaceID,
		TokenHash:   hashStr,
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("CreateMCPSessionToken: %v", err)
	}
	return rawStr
}

func (e *matrixEnv) waitForFileContent(path string, want string, timeout time.Duration) {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	var last string
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			last = string(data)
			if strings.Contains(last, want) {
				return
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("file %s did not contain %q within %s; last=%q", path, want, timeout, last)
}

func asyncSendAndWait(e *matrixEnv, wsID int64, content string, wantFailed bool, timeout time.Duration) <-chan event.OutputEvent {
	ch := e.subscribeEvents()
	out := make(chan event.OutputEvent, 1)
	go func() {
		e.sendMessage(wsID, content)
		deadline := time.After(timeout)
		for {
			select {
			case ev := <-ch:
				if ev.WorkspaceId != wsID {
					continue
				}
				if (ev.Type == event.EventAgentDone && !wantFailed) || (ev.Type == event.EventAgentFailed && wantFailed) {
					out <- ev
					return
				}
			case <-deadline:
				return
			}
		}
	}()
	return out
}

// waitQueueNoticeDelivered waits until the fake CLI receives a prompt for cwd
// containing marker (the Bot context update notice delivered after a busy turn).
func (e *matrixEnv) waitPromptContains(cwd, marker string, timeout time.Duration) fakeRecord {
	return e.waitForRecord(timeout, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(cwd) && strings.Contains(r.Text, marker)
	})
}
