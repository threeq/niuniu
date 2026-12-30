package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Version is set at build time via -ldflags -X main.Version=...
var Version = "dev"

// Built-in tool groups that a scene can hide via --disable-tool-groups, so the
// agent's toolset stays focused (e.g. the office assistant has no use for
// cross-agent coordination or a git/harness gate). Names are part of the scene
// contract (scene YAML disable_tool_groups) — keep them stable.
const (
	toolGroupMultiAgent = "multi-agent"  // blackboard_* + inbox_*
	toolGroupHarness    = "harness"      // harness_pre_commit_check + gate_run + gate_results
	toolGroupLocalRun   = "local-runner" // local_exec / local_read / local_sync (Epic #526 子B)
)

// Opt-in tool groups: OFF by default, registered ONLY when named in
// --enable-tool-groups. Used for privacy-sensitive tools that must never appear
// unless a scene explicitly turns them on (mirror of disable_tool_groups, but
// inverted default). Set by scene projection from scene YAML enable_tool_groups.
const (
	toolGroupBrowserHistory = "browser-history" // read_browser_history (info-radar 路子 A)
)

// parseToolGroups turns a comma-separated --disable-tool-groups value into a
// set. Blank entries are skipped; unknown names are kept (harmless — no
// registration consults them) so older/newer launchers don't error.
func parseToolGroups(csv string) map[string]bool {
	out := map[string]bool{}
	for _, g := range strings.Split(csv, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out[g] = true
		}
	}
	return out
}

func main() {
	// Subcommand dispatch — checked BEFORE flag.Parse because the
	// worktree-{create,remove} hooks read JSON from stdin and have no
	// CLI flags to parse. Falling through to the default MCP server
	// behavior would just block reading mcp-go's stdio framing.
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "worktree-create":
			os.Exit(runWorktreeCreate(os.Stdin, os.Stdout, os.Stderr))
		case "worktree-remove":
			os.Exit(runWorktreeRemove(os.Stdin, os.Stdout, os.Stderr))
		case "read-hook":
			// PreToolUse hook for the built-in Read tool: reroutes large
			// images / binary documents to the niuniu MCP fast-path tools,
			// with loop-prevention so fast-path fallbacks reach built-in
			// Read exactly once. See readhook.go.
			os.Exit(runReadHook(os.Stdin, os.Stdout, os.Stderr))
		}
	}

	apiBase := flag.String("api-base", "", "niuniu API server URL (required)")
	workspaceID := flag.Int64("workspace-id", 0, "workspace ID (enables workspace tools)")
	projectID := flag.Int64("project-id", 0, "project ID (enables project tools)")
	// --inbox-dir is kept for backward compatibility with older launch scripts,
	// but is no longer used — inbox storage is managed by the server process now
	// and reached via /mcp/inbox/{send,read}.
	_ = flag.String("inbox-dir", "", "deprecated: inbox directory (ignored; retained for backward compatibility)")
	agentName := flag.String("agent-name", "agent", "agent name for attribution")
	// --disable-tool-groups hides whole groups of built-in tools (comma-separated)
	// so a scene can keep the agent's toolset focused. Recognized groups:
	//   multi-agent — blackboard_* + inbox_* (cross-agent coordination)
	//   harness     — harness_pre_commit_check + gate_run + gate_results
	// Unknown names are ignored. Set by scene projection from disable_tool_groups.
	disableToolGroups := flag.String("disable-tool-groups", "", "comma-separated built-in tool groups to hide (multi-agent,harness)")
	// --enable-tool-groups turns ON opt-in groups that are OFF by default
	// (privacy-sensitive tools). Recognized: browser-history. Set by scene
	// projection from scene YAML enable_tool_groups.
	enableToolGroups := flag.String("enable-tool-groups", "", "comma-separated opt-in tool groups to enable (browser-history)")
	flag.Parse()

	disabledGroups := parseToolGroups(*disableToolGroups)
	enabledGroups := parseToolGroups(*enableToolGroups)

	if *apiBase == "" {
		fmt.Fprintf(os.Stderr, "--api-base is required\n")
		os.Exit(1)
	}

	s := server.NewMCPServer("niuniu", Version)
	api := &apiClient{
		base:      strings.TrimRight(*apiBase, "/"),
		client:    &http.Client{Timeout: 30 * time.Second},
		authToken: os.Getenv("NIUNIU_MCP_TOKEN"),
	}

	// niuniu_permission_prompt forwards Claude CLI permission prompts to the
	// niuniu server, which blocks until the user decides via chat UI. Always
	// register — it is independent of project / workspace / harness flags.
	registerPermissionPromptTool(s, api)

	// niuniu_ask_user_question forwards multiple-choice user questions to the
	// niuniu chat UI (substitute for Claude Code's built-in AskUserQuestion
	// which requires a TTY). Always registered; only useful with a workspace
	// context but we let it be tried so 401 surfaces cleanly upstream.
	registerAskUserTool(s, api)

	// External API proxy — replacement for the 10 old L4 work-item tools.
	// Three generic tools (call_external_api, list_providers, get_provider_schema)
	// tunnel to /mcp/external-proxy/* on the niuniu server.
	registerExternalProxyTools(s, api)

	// Data integration proxy — run_data_query tunnels to /mcp/data-proxy/query,
	// which runs the three-layer gate + audit before executing a read-only query.
	registerDataProxyTools(s, api)

	// Operable capability descriptions (Epic #726 / #738) — describe_source
	// returns how to drive a provider or data source (operations/scope, limits,
	// examples), generated from the confirmed contract. The discovery surface
	// that lets an agent onboard-and-use a new source without reading its docs.
	registerCapabilityTools(s, api)

	// Integration draft pipeline (Epic #726 / #734) — draft_integration and
	// get_integration_draft. Deliberately no publish tool: an agent may propose
	// an integration, only the user may grant it.
	registerDraftTools(s, api)

	// One-sentence connection pipeline — propose_connection +
	// get_connection_state. The server owns credential -> grant -> bind ->
	// publish ordering; approving stays a user click on the card.
	registerConnectionTools(s, api)

	// Sandbox operation functions (Epic #726 / #739). Registers the generic
	// list/call pair plus one dynamic tool per published function, named
	// ext__<source>__<function>. The registration never blocks startup: a
	// failure leaves the generic tools in place.
	registerOperationFunctionTools(s, api)

	// Data dashboards — pin_query / list_dashboards tunnel to /mcp/dashboards/*.
	// pin_query records the current workspace (from the session token) as the
	// pinned query's origin so the chart can link back to this workspace.
	registerDashboardTools(s, api)

	// Read-accel document fast path (#281) — read_document extracts text from
	// PDF/Office files purely in Go (no external runtime), or just metadata with
	// meta_only=true. Always registered: it operates on local file paths and
	// needs no project/workspace context or API calls. On parse failure it emits
	// a {fallback:"read",...} envelope steering the agent to the built-in Read.
	registerDocumentTools(s, api)
	// spill_read: lets the agent page back tool results that were replaced by a
	// spill:// locator instead of re-running the tool. Workspace-scoped by the
	// MCP bearer token server-side.
	registerSpillTool(s, api)

	// Read-accel image fast path + optional OCR (#283) — read_image OCRs
	// images to text when Tesseract is installed, else degrades to model
	// vision (downsampled image) with an install-guide link. Always
	// registered: it operates on local file paths, probes Tesseract itself,
	// and never errors on a missing OCR engine.
	registerImageTools(s)

	// browser-history group (info-radar 路子 A) — read_browser_history reads the
	// LOCAL browser history DBs directly. OFF by default; registered ONLY when a
	// scene opts in via enable_tool_groups (today: info-radar). Privacy-sensitive,
	// so it must never appear unless explicitly enabled.
	if enabledGroups[toolGroupBrowserHistory] {
		registerBrowserHistoryTools(s)
	}

	// create_managed_task (#391) — the conversational office assistant uses this
	// to stand up a recurring scheduled task from a natural-language request. The
	// server provisions the backing workspace + cron schedule from the MCP
	// token's owner, so it needs no project/workspace flag — always registered.
	registerManagedTaskTool(s, api)

	// Shared model library (design 2026-11-19 §11.2): ten owner-level tools over
	// /api/models, /api/model-usage and /api/model-budget. They need no
	// project/workspace flag; the project soft-cap tool defaults to this
	// workspace's project when one is bound.
	modelPid := ""
	if *projectID > 0 {
		modelPid = strconv.FormatInt(*projectID, 10)
	}
	registerModelTools(s, api, modelPid)

	if *projectID > 0 {
		pid := strconv.FormatInt(*projectID, 10)
		registerProjectTools(s, api, pid)
		// IM Bot onboarding tools (Epic #555 T4): five project-scoped tools for
		// the guidance agent. The pid closure is captured at registration time;
		// no project_id argument is exposed to the agent.
		registerIMBotTools(s, api, pid)
		// Generic credential-link tools (issue #727): mint a one-time secure
		// link for a provider credential or data source, and query whether a
		// credential is stored (boolean only). Project-scoped like the IM Bot
		// tools, since the link's owner is resolved from the project.
		registerCredentialTools(s, api, pid)
	}

	if *workspaceID > 0 {
		wsid := strconv.FormatInt(*workspaceID, 10)
		// multi-agent group: cross-agent coordination primitives. A single-agent
		// scene (e.g. the office assistant) hides them via disable_tool_groups.
		if !disabledGroups[toolGroupMultiAgent] {
			registerBlackboardTools(s, api, wsid, *agentName)
			// Inbox tools also require a workspace ID — the server keys inbox
			// storage by workspace and we send it in the request body.
			registerInboxTools(s, api, *workspaceID, *agentName)
			// Cross-workspace agent messaging (same project): discover peers and
			// message another workspace's agent directly.
			registerWorkspaceMessageTools(s, api)
		}
		// harness group: pre-commit gate check (agent calls before `git commit`).
		// No-repo scenes (no git, no harness) hide it via disable_tool_groups.
		if !disabledGroups[toolGroupHarness] {
			registerPreCommitTool(s, api, wsid)
		}
		// White-box memory tools (generate/extract/search/consolidate).
		// Owner is derived server-side from the workspace.
		registerMemoryTools(s, api, wsid)
		// Bot four-scope memory tools (search/write/update/supersede/forget).
		// Owner/Bot are derived server-side from the authenticated workspace;
		// non-Bot workspaces are rejected by the server with a clear boundary error.
		registerBotMemoryTools(s, api, wsid)
		// Bot operational-asset self-modification (policy-gated, versioned, audited).
		registerBotAssetTools(s, api, wsid)
		// Formal Bot task creation/listing from the Bot main conversation.
		registerBotTaskTools(s, api, wsid)
		registerBotTaskMessageTools(s, api, wsid)
		// Bot<->Bot discussion group discovery/send/history (task #53).
		registerBotGroupTools(s, api, wsid)
		// Proactive Bot IM send + binding discovery (bot_send_im_message /
		// send_im_message / bot_im_bindings_list).
		registerBotIMTools(s, api, wsid)
		// Aggregated Bot overview / project progress (one call instead of many).
		registerBotOverviewTools(s, api, wsid)
		// Bot management tools from the main conversation (server-side policy
		// gate + owner/bot auth derived from the workspace token): automation
		// CRUD/trigger/runs, Skill lifecycle, Connector management/call and Bot
		// memory management.
		registerBotAutomationTools(s, api, wsid)
		registerBotSkillTools(s, api, wsid)
		registerBotConnectorTools(s, api, wsid)
		registerBotMemoryManagementTools(s, api, wsid)
		// Local knowledge-base ingestion (ingest_directory): scan a local
		// directory -> slice -> write memories via the memory extract endpoint +
		// blackboard for idempotency. Retrieval reuses memory_search.
		registerKnowledgeTools(s, api, wsid, *agentName)
		// First-class KB retrieval (kb_search / kb_list): keyword FTS over the
		// owner-scoped Knowledge Base index, restricted to KBs bound to this
		// workspace's project. Distinct from ingest_directory + memory_search.
		registerKBTools(s, api, wsid)
		// local-runner group (Epic #526 子B): local_exec/local_read/local_sync.
		// The server disables this group in the generated .mcp.json whenever the
		// workspace has no online desktop runner, so the tools appear only when a
		// runner is live and the agent otherwise falls back to server execution.
		if !disabledGroups[toolGroupLocalRun] {
			registerLocalRunnerTools(s, api)
		}
	}

	// Gate tools (gate_run / gate_results) are issue-bound / workspace-scoped —
	// they do not depend on a harness run, so register unconditionally whenever
	// a workspace is bound (unless the harness group is disabled for this scene).
	if *workspaceID > 0 && !disabledGroups[toolGroupHarness] {
		wsid := strconv.FormatInt(*workspaceID, 10)
		registerHarnessTools(s, api, wsid)
		registerCheckpointTools(s, api, wsid)
	}

	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

// --- HTTP client ---

type apiClient struct {
	base      string
	client    *http.Client
	authToken string // raw MCP session token from NIUNIU_MCP_TOKEN env var
}

// permissionPromptClient is used ONLY for /mcp/permission-prompt — that route
// blocks server-side until the user decides (default 2h). The shared
// apiClient has a 30s timeout which would prematurely drop the wait.
// Timeout: 0 means no client-side ceiling; ctx propagation handles
// agent-killed cancellation.
var permissionPromptClient = &http.Client{Timeout: 0}

// askUserClient mirrors permissionPromptClient — same blocking semantics
// (the server waits until the user answers in chat).
var askUserClient = &http.Client{Timeout: 0}

// addAuth adds the Authorization header if a token is configured.
func (c *apiClient) addAuth(req *http.Request) {
	if c.authToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.authToken)
	}
}

func (c *apiClient) get(path string) ([]byte, error) {
	req, err := http.NewRequest("GET", c.base+path, nil)
	if err != nil {
		return nil, err
	}
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

func (c *apiClient) post(path string, payload any) ([]byte, error) {
	var buf bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&buf).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequest("POST", c.base+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

func (c *apiClient) delete(path string) ([]byte, error) {
	req, err := http.NewRequest("DELETE", c.base+path, nil)
	if err != nil {
		return nil, err
	}
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

// requireString extracts a required string argument. Returns error tool result if missing.
func requireString(args map[string]any, key string) (string, *mcp.CallToolResult) {
	v, ok := args[key].(string)
	if !ok || v == "" {
		return "", mcp.NewToolResultError(fmt.Sprintf("%s is required and must be a non-empty string", key))
	}
	return v, nil
}

// requireNumber extracts a required number argument.
func requireNumber(args map[string]any, key string) (float64, *mcp.CallToolResult) {
	v, ok := args[key].(float64)
	if !ok {
		return 0, mcp.NewToolResultError(fmt.Sprintf("%s is required and must be a number", key))
	}
	return v, nil
}

// patch sends a JSON-encoded PATCH and returns the response body. Mirrors
// post in error handling — non-2xx codes surface as an error carrying the
// full response body so callers (e.g. external-work-item write tools) can
// pull error_kind/message out of the 403 write_disabled envelope.
func (c *apiClient) patch(path string, payload any) ([]byte, error) {
	var buf bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&buf).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequest("PATCH", c.base+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

// put sends a JSON-encoded PUT and returns the response body. Mirrors post —
// the issue write routes (update / move / lifecycle / labels / checklist
// update) are all PUT on the niuniu server.
func (c *apiClient) put(path string, payload any) ([]byte, error) {
	var buf bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&buf).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequest("PUT", c.base+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

func (c *apiClient) doDelete(path string) error {
	req, err := http.NewRequest("DELETE", c.base+path, nil)
	if err != nil {
		return err
	}
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return nil
}

// --- Project tools ---

func registerProjectTools(s *server.MCPServer, api *apiClient, pid string) {
	s.AddTool(
		mcp.NewTool("get_project_summary",
			mcp.WithDescription("Project overview: project info and session counts grouped by Bot."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			projectData, err := api.get("/mcp/projects/" + pid)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			sessionsData, err := api.get("/mcp/projects/" + pid + "/sessions")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			var grouped struct {
				Groups []struct {
					Sessions []map[string]any `json:"sessions"`
				} `json:"groups"`
			}
			_ = json.Unmarshal(sessionsData, &grouped)
			byStatus := map[string]int{}
			total := 0
			for _, g := range grouped.Groups {
				for _, sess := range g.Sessions {
					total++
					if st, ok := sess["status"].(string); ok {
						byStatus[st]++
					}
				}
			}
			statsJSON, _ := json.Marshal(map[string]any{"total_sessions": total, "by_status": byStatus})
			result := fmt.Sprintf(`{"project":%s,"sessions":%s,"stats":%s}`,
				string(projectData), string(sessionsData), string(statsJSON))
			return mcp.NewToolResultText(result), nil
		},
	)
}

func registerBlackboardTools(s *server.MCPServer, api *apiClient, wsid, agentName string) {
	s.AddTool(
		mcp.NewTool("blackboard_read",
			mcp.WithDescription("Read an entry from the shared blackboard by key"),
			mcp.WithString("key", mcp.Description("Entry key"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			key, errRes := requireString(args, "key")
			if errRes != nil {
				return errRes, nil
			}
			data, err := api.get("/mcp/sessions/" + wsid + "/team/blackboard?key=" + url.QueryEscape(key))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if len(data) == 0 || string(data) == "null" {
				return mcp.NewToolResultText("not found"), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("blackboard_write",
			mcp.WithDescription("Write an entry to the shared blackboard"),
			mcp.WithString("key", mcp.Description("Entry key"), mcp.Required()),
			mcp.WithString("type", mcp.Description("Entry type: plan, code, review, result, error, status"), mcp.Required()),
			mcp.WithString("content", mcp.Description("Entry content"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			key, errRes := requireString(args, "key")
			if errRes != nil {
				return errRes, nil
			}
			typ, errRes := requireString(args, "type")
			if errRes != nil {
				return errRes, nil
			}
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			body := map[string]string{
				"key":      key,
				"type":     typ,
				"content":  content,
				"producer": agentName,
			}
			_, err := api.post("/mcp/sessions/"+wsid+"/team/blackboard", body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText("ok"), nil
		},
	)

	s.AddTool(
		mcp.NewTool("blackboard_list",
			mcp.WithDescription("List entries on the shared blackboard"),
			mcp.WithString("type_filter", mcp.Description("Filter by entry type")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			path := "/mcp/sessions/" + wsid + "/team/blackboard"
			if v, ok := req.GetArguments()["type_filter"].(string); ok && v != "" {
				path += "?type=" + url.QueryEscape(v)
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

// --- Inbox tools (HTTP-backed) ---

// inboxMessage mirrors service.InboxMessage on the server side, decoded from
// the JSON returned by POST /mcp/inbox/read.
type inboxMessage struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp"`
	MessageID string `json:"messageId"`
	Read      bool   `json:"read"`
}

// postWithAgentHeader posts a JSON payload and sets X-Niuniu-Agent. The shared
// apiClient.post helper has no header hook, so inbox_send (which must prove
// sender identity to the server) uses this local variant.
func (c *apiClient) postWithAgentHeader(path string, payload any, agent string) ([]byte, error) {
	var buf bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&buf).Encode(payload); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequest("POST", c.base+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if agent != "" {
		req.Header.Set("X-Niuniu-Agent", agent)
	}
	c.addAuth(req)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API %s returned %d: %s", path, resp.StatusCode, string(body))
	}
	return body, nil
}

func registerInboxTools(s *server.MCPServer, api *apiClient, workspaceID int64, agentName string) {
	s.AddTool(
		mcp.NewTool("inbox_send",
			mcp.WithDescription("Send a message to a team member's inbox"),
			mcp.WithString("to", mcp.Description("Recipient name"), mcp.Required()),
			mcp.WithString("text", mcp.Description("Message text"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			to, errRes := requireString(args, "to")
			if errRes != nil {
				return errRes, nil
			}
			text, errRes := requireString(args, "text")
			if errRes != nil {
				return errRes, nil
			}
			body := map[string]any{
				"workspace_id": workspaceID,
				"to":           to,
				"text":         text,
			}
			if _, err := api.postWithAgentHeader("/mcp/inbox/send", body, agentName); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText("sent"), nil
		},
	)

	s.AddTool(
		mcp.NewTool("inbox_read",
			mcp.WithDescription("Read unread messages from your inbox"),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			body := map[string]any{
				"workspace_id": workspaceID,
				"agent":        agentName,
			}
			data, err := api.post("/mcp/inbox/read", body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			var messages []inboxMessage
			if err := json.Unmarshal(data, &messages); err != nil || len(messages) == 0 {
				return mcp.NewToolResultText("no messages"), nil
			}
			var b strings.Builder
			for i, m := range messages {
				if i > 0 {
					b.WriteString("\n")
				}
				fmt.Fprintf(&b, "[%d] from %s at %s: %s", i+1, m.From, m.Timestamp, m.Text)
			}
			return mcp.NewToolResultText(b.String()), nil
		},
	)
}

// --- White-box memory tools ---

// registerMemoryTools wires the three memory tools that close the memory loop:
// generate (distill from session — pass source_path to record an extract from a
// deliverable/diff instead), search (retrieve), and consolidate (idle dedup/tidy,
// the "Dream" pass). All key off the workspace; the server derives owner +
// project from it.
func registerWorkspaceMessageTools(s *server.MCPServer, api *apiClient) {
	s.AddTool(
		mcp.NewTool("list_sessions",
			mcp.WithDescription("List peer sessions of THIS session: live sessions in the same project "+
				"(session id, title, status). Use a returned session_id with send_session_message."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/peer-sessions")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			var resp struct {
				Data []struct {
					SessionID       int64  `json:"session_id"`
					Title           string `json:"title"`
					Status          string `json:"status"`
					AgentStatus     string `json:"agent_status"`
					ProjectID       int64  `json:"project_id"`
					ParentSessionID int64  `json:"parent_session_id"`
				} `json:"data"`
			}
			if err := json.Unmarshal(data, &resp); err != nil {
				return mcp.NewToolResultError("decode peer sessions: " + err.Error()), nil
			}
			if len(resp.Data) == 0 {
				return mcp.NewToolResultText("no peer sessions in this project"), nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "本项目共 %d 个可通信会话：\n", len(resp.Data))
			for _, w := range resp.Data {
				fmt.Fprintf(&b, "- session#%d「%s」 status=%s agent=%s\n",
					w.SessionID, w.Title, w.Status, w.AgentStatus)
			}
			return mcp.NewToolResultText(b.String()), nil
		},
	)

	s.AddTool(
		mcp.NewTool("send_session_message",
			mcp.WithDescription("Send a message to ANOTHER session's agent in the same project (agent-to-agent). "+
				"The message is delivered into that session's chat and starts its agent if idle (queued if busy). "+
				"A completed target session is restarted in place so its original agent continues — do not create "+
				"a replacement session or sub-task for it. Returns message_id; pass it as reply_to when answering."),
			mcp.WithNumber("session_id", mcp.Description("Target session ID (from list_sessions)"), mcp.Required()),
			mcp.WithString("text", mcp.Description("Message body for the other agent"), mcp.Required()),
			mcp.WithString("reply_to", mcp.Description("message_id of the peer message you are answering (optional)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			text, errRes := requireString(args, "text")
			if errRes != nil {
				return errRes, nil
			}
			body := map[string]any{"text": text}
			if v, ok := args["session_id"].(float64); ok && v > 0 {
				body["target_session_id"] = int64(v)
			}
			if _, has := body["target_session_id"]; !has {
				return mcp.NewToolResultError("session_id is required"), nil
			}
			if v, ok := args["reply_to"].(string); ok && strings.TrimSpace(v) != "" {
				body["reply_to"] = v
			}
			data, err := api.post("/mcp/session-messages/send", body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

func registerMemoryTools(s *server.MCPServer, api *apiClient, wsid string) {
	memTypeDesc := "Type: pattern, gotcha, decision, error_fix, note, or reference"
	const boundaryNote = " Project memory (this tool) is separate from Bot memory: in a Bot workspace use bot_memory_* tools instead (Bot main chat has no project)."

	s.AddTool(
		mcp.NewTool("memory_generate",
			mcp.WithDescription("Save a durable project memory distilled from this session (decisions, conventions, insights worth remembering next time). "+
				"When the memory comes from a specific produced artifact or diff, also pass source_path so it is recorded with that traceability anchor."+boundaryNote),
			mcp.WithString("title", mcp.Description("Short title"), mcp.Required()),
			mcp.WithString("content", mcp.Description("Detailed memory content"), mcp.Required()),
			mcp.WithString("mem_type", mcp.Description(memTypeDesc)),
			mcp.WithString("source_path", mcp.Description("Optional: file path / diff anchor the memory was extracted from. When set, the memory is recorded with this source for traceability.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			title, errRes := requireString(args, "title")
			if errRes != nil {
				return errRes, nil
			}
			content, errRes := requireString(args, "content")
			if errRes != nil {
				return errRes, nil
			}
			body := map[string]any{"title": title, "content": content}
			if v, ok := args["mem_type"].(string); ok && v != "" {
				body["mem_type"] = v
			}
			// With a source anchor this is an "extract" (traceable to a produced
			// artifact/diff); without one it's a session-distilled memory. The two
			// keep distinct server endpoints; route by source_path presence.
			endpoint := "/mcp/sessions/" + wsid + "/memory/generate"
			if sp, ok := args["source_path"].(string); ok && sp != "" {
				body["source_path"] = sp
				endpoint = "/mcp/sessions/" + wsid + "/memory/extract"
			}
			data, err := api.post(endpoint, body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("memory_search",
			mcp.WithDescription("Search durable memories by keyword (title/content), optionally filtered by type. "+
				"Returns the top matches (title matches rank first, then newest). The project memory file injected at session start is only a bounded index — use this tool to retrieve older/unlisted memories. "+
				"Pass scope to search one unified scope across all memory systems: bot (Bot long-term memory, requires a Bot-owned workspace), project (Bot project notes + task-generated project memories, scope_id = project id; defaults to the workspace project), user, or run (scope_id = run id). Single source: source is bot_store, project_store or agent_native."+boundaryNote),
			mcp.WithString("query", mcp.Description("Search keyword; empty returns the newest memories")),
			mcp.WithString("mem_type", mcp.Description(memTypeDesc)),
			mcp.WithNumber("limit", mcp.Description("Max memories to return (default 20, max 100)")),
			mcp.WithString("scope", mcp.Description("Optional unified scope: bot | project | user | run. Omit for the owner-wide project-memory listing.")),
			mcp.WithNumber("scope_id", mcp.Description("Scope id for scope=project (project id) or scope=run (run id)")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			path := "/mcp/sessions/" + wsid + "/memory"
			q := url.Values{}
			if v, ok := args["query"].(string); ok && v != "" {
				q.Set("q", v)
			}
			if v, ok := args["mem_type"].(string); ok && v != "" {
				q.Set("type", v)
			}
			if v, ok := args["limit"].(float64); ok && int(v) > 0 {
				q.Set("limit", strconv.Itoa(int(v)))
			}
			if v, ok := args["scope"].(string); ok && v != "" {
				q.Set("scope", v)
			}
			if v, ok := args["scope_id"].(float64); ok && v > 0 {
				q.Set("scope_id", strconv.Itoa(int(v)))
			}
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			data, err := api.get(path)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(spillToolResult(api, string(data))), nil
		},
	)

	s.AddTool(
		mcp.NewTool("memory_consolidate",
			mcp.WithDescription("Idle tidy pass: de-duplicate and consolidate memories (keeps newest per title, soft-deletes redundant ones). Returns a summary."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.post("/mcp/sessions/"+wsid+"/memory/consolidate", map[string]any{})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("memory_update",
			mcp.WithDescription("Update an existing project memory by id (e.g. correct an outdated insight). Reversible: the prior version is snapshotted. Omitted fields keep their current value."+boundaryNote),
			mcp.WithNumber("id", mcp.Description("Memory id (from memory_search)"), mcp.Required()),
			mcp.WithString("title", mcp.Description("New title (optional)")),
			mcp.WithString("content", mcp.Description("New content (optional)")),
			mcp.WithString("mem_type", mcp.Description(memTypeDesc)),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			idF, ok := args["id"].(float64)
			if !ok {
				return mcp.NewToolResultError("id is required"), nil
			}
			body := map[string]any{"id": int64(idF)}
			if v, ok := args["title"].(string); ok && v != "" {
				body["title"] = v
			}
			if v, ok := args["content"].(string); ok && v != "" {
				body["content"] = v
			}
			if v, ok := args["mem_type"].(string); ok && v != "" {
				body["mem_type"] = v
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/memory/update", body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("memory_delete",
			mcp.WithDescription("Soft-delete (archive) a stale/outdated memory by id. Reversible: it is archived, not erased, and can be brought back with memory_restore."),
			mcp.WithNumber("id", mcp.Description("Memory id (from memory_search)"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			idF, ok := req.GetArguments()["id"].(float64)
			if !ok {
				return mcp.NewToolResultError("id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/memory/delete", map[string]any{"id": int64(idF)})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("memory_restore",
			mcp.WithDescription("Restore a previously soft-deleted (archived) memory by id."),
			mcp.WithNumber("id", mcp.Description("Memory id"), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			idF, ok := req.GetArguments()["id"].(float64)
			if !ok {
				return mcp.NewToolResultError("id is required"), nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/memory/restore", map[string]any{"id": int64(idF)})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

// --- Harness gate tools (issue-bound / workspace-scoped) ---

func registerHarnessTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("gate_run",
			mcp.WithDescription("Execute the workspace's engineering-standard gate checks now and return the verdict ({checks, blocking}). Results are persisted, so gate_results replays them afterwards."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.post("/mcp/sessions/"+wsid+"/harness/gate-check", nil)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	// gate_results intentionally does NOT filter by run ID — returns latest workspace checks
	s.AddTool(
		mcp.NewTool("gate_results",
			mcp.WithDescription("Get the latest gate check results"),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/sessions/" + wsid + "/harness/checks")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

// --- Autohost 安全网: hidden-ref checkpoint tools (workspace-scoped) ---

// registerCheckpointTools exposes the hidden-ref checkpoint system to the agent:
// view the step-by-step timeline, inspect a step's diff, take a manual snapshot,
// and one-click revert the worktree to a checkpoint (without losing later work —
// the refs survive). All are thin forwarders to /mcp/sessions/<wsid>/checkpoints*.
func registerCheckpointTools(s *server.MCPServer, api *apiClient, wsid string) {
	s.AddTool(
		mcp.NewTool("checkpoint_timeline",
			mcp.WithDescription("List this workspace's autohost checkpoints (refs/niuniu/<ws>/<issue>/<step>): a step-by-step snapshot timeline with kind (advance/gate_pass/autohost_final/manual), gate status, label and time. Use it to find a step to diff or revert to."),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			data, err := api.get("/mcp/sessions/" + wsid + "/checkpoints")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("checkpoint_diff",
			mcp.WithDescription("Show the file-level diff a single checkpoint introduced (its snapshot vs the previous one). Pass a checkpoint_id from checkpoint_timeline."),
			mcp.WithNumber("checkpoint_id", mcp.Required(), mcp.Description("The checkpoint row id (from a repo entry in checkpoint_timeline).")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			cid, errRes := requireNumber(req.GetArguments(), "checkpoint_id")
			if errRes != nil {
				return errRes, nil
			}
			data, err := api.get("/mcp/sessions/" + wsid + "/checkpoints/" + strconv.FormatInt(int64(cid), 10) + "/diff")
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("checkpoint_create",
			mcp.WithDescription("Take a manual checkpoint (hidden-ref snapshot) of the current worktree state, so you can revert to it later. Optional label describes the moment."),
			mcp.WithString("label", mcp.Description("Short description of what this checkpoint captures (optional).")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			label, _ := req.GetArguments()["label"].(string)
			data, err := api.post("/mcp/sessions/"+wsid+"/checkpoints", map[string]any{"label": label})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("checkpoint_revert",
			mcp.WithDescription("Revert every repo worktree to a checkpoint step (from checkpoint_timeline). Restores files exactly to that snapshot WITHOUT deleting later checkpoints, so no work is lost — you can revert forward again. Use it to precisely roll back a bad multi-step change."),
			mcp.WithNumber("step", mcp.Required(), mcp.Description("The checkpoint step number to rewind the worktree(s) to.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			step, errRes := requireNumber(req.GetArguments(), "step")
			if errRes != nil {
				return errRes, nil
			}
			data, err := api.post("/mcp/sessions/"+wsid+"/checkpoints/revert", map[string]any{"step": int(step)})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(string(data)), nil
		},
	)
}

// --- Permission prompt tool ---

// registerPermissionPromptTool registers the niuniu_permission_prompt MCP
// tool. Claude CLI invokes this (via --permission-prompt-tool) whenever it
// needs user approval for a tool call; we forward the request to the niuniu
// server, which surfaces a confirmation dialog in the chat UI and blocks
// until the user decides (default 2h). The shape of the response is the
// Anthropic-defined contract: {"behavior":"allow","updatedInput":{...}} or
// {"behavior":"deny","message":"..."}.
// decodePermissionToolInput normalizes the permission-prompt tool arguments.
// Claude CLI versions differ on the wire shape: classic builds send tool_input
// as an object, while newer builds can stringify it (or omit it for no-arg
// tools). Accept all of these instead of failing every gated tool call.
func decodePermissionToolInput(args map[string]any) (map[string]any, bool) {
	raw, present := args["tool_input"]
	if !present {
		if alt, ok := args["input"]; ok {
			raw = alt
			present = true
		}
	}
	if !present || raw == nil {
		return map[string]any{}, true
	}
	switch v := raw.(type) {
	case map[string]any:
		return v, true
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return map[string]any{}, true
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(trimmed), &m); err == nil && m != nil {
			return m, true
		}
		return map[string]any{"raw_input": v}, true
	default:
		b, err := json.Marshal(v)
		if err == nil {
			var m map[string]any
			if derr := json.Unmarshal(b, &m); derr == nil && m != nil {
				return m, true
			}
		}
		return map[string]any{"raw_input": v}, true
	}
}

func registerPermissionPromptTool(s *server.MCPServer, api *apiClient) {
	s.AddTool(
		mcp.NewTool("niuniu_permission_prompt",
			mcp.WithDescription("Prompt the user (via niuniu chat UI) to approve or deny a tool invocation. Blocks until the user decides or until the workspace timeout (default 2h)."),
			mcp.WithString("tool_name",
				mcp.Required(),
				mcp.Description("Name of the tool whose invocation needs approval (e.g. 'Bash', 'Edit')."),
			),
			mcp.WithObject("tool_input",
				mcp.Required(),
				mcp.Description("Original tool input as JSON object — passed through to niuniu so the user sees what Claude wants to do."),
			),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			toolName, errRes := requireString(args, "tool_name")
			if errRes != nil {
				return errRes, nil
			}
			toolInput, ok := decodePermissionToolInput(args)
			if !ok {
				return mcp.NewToolResultError("tool_input is required and must be an object"), nil
			}

			body, err := json.Marshal(map[string]any{
				"tool_name":  toolName,
				"tool_input": toolInput,
			})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			httpReq, err := http.NewRequestWithContext(ctx, "POST", api.base+"/mcp/permission-prompt", bytes.NewReader(body))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			httpReq.Header.Set("Content-Type", "application/json")
			if api.authToken != "" {
				httpReq.Header.Set("Authorization", "Bearer "+api.authToken)
			}
			resp, err := permissionPromptClient.Do(httpReq)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			defer resp.Body.Close()
			respBytes, err := io.ReadAll(resp.Body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if resp.StatusCode != http.StatusOK {
				return mcp.NewToolResultError(fmt.Sprintf("server returned %d: %s", resp.StatusCode, string(respBytes))), nil
			}
			// Claude CLI parses the tool result text as JSON {behavior, ...}.
			return mcp.NewToolResultText(string(respBytes)), nil
		},
	)
}

// --- Ask-user-question tool ---

// registerAskUserTool registers niuniu_ask_user_question — the chat-routable
// substitute for Claude Code's built-in AskUserQuestion (which fails in
// niuniu's non-PTY sessions because there is no TTY for the multiple-choice
// UI). The agent posts a `questions` array; the niuniu server surfaces a
// card in chat and blocks until the user submits answers (default 2h).
//
// Response JSON: {"answered": true, "answers": [{"question": "...",
// "labels": ["..."], "notes": "..."}]} on success, or
// {"answered": false, "reason": "timeout"|"cancelled"} when the request
// hits a terminal non-answer state.
func registerAskUserTool(s *server.MCPServer, api *apiClient) {
	s.AddTool(
		mcp.NewTool("niuniu_ask_user_question",
			mcp.WithDescription("Ask the user one or more multiple-choice questions via the niuniu chat UI. Use this INSTEAD of AskUserQuestion — AskUserQuestion has no TTY in niuniu and will error out. Blocks until the user answers or the workspace timeout fires (default 2h)."),
			mcp.WithArray("questions",
				mcp.Required(),
				mcp.Description("Array of 1-4 question objects. Each: {question: string (the prompt), header: string (short legend ≤12 chars shown above the prompt — like a fieldset legend), multiSelect: bool, options: [{label: string (1-5 words, must be unique within the question; reserved label '__other__' is forbidden), description?: string (optional explanatory text), preview?: string (optional renderable preview — code snippet/mockup/comparison shown when the option is focused), recommended?: bool (mark the suggested default — UI highlights with a star)}]}. The UI always appends an implicit 'Other' choice with free-text input — do not add it yourself."),
			),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			rawQuestions, ok := args["questions"].([]any)
			if !ok || len(rawQuestions) == 0 {
				return mcp.NewToolResultError("questions is required and must be a non-empty array"), nil
			}
			// Pass the agent-supplied JSON through verbatim. The niuniu server
			// owns schema validation (api/mcp_ask_user.go) — duplicating it
			// here drifts.
			body, err := json.Marshal(map[string]any{"questions": rawQuestions})
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			httpReq, err := http.NewRequestWithContext(ctx, "POST", api.base+"/mcp/ask-user-question", bytes.NewReader(body))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			httpReq.Header.Set("Content-Type", "application/json")
			if api.authToken != "" {
				httpReq.Header.Set("Authorization", "Bearer "+api.authToken)
			}
			resp, err := askUserClient.Do(httpReq)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			defer resp.Body.Close()
			respBytes, err := io.ReadAll(resp.Body)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			if resp.StatusCode != http.StatusOK {
				return mcp.NewToolResultError(fmt.Sprintf("server returned %d: %s", resp.StatusCode, string(respBytes))), nil
			}
			return mcp.NewToolResultText(string(respBytes)), nil
		},
	)
}
