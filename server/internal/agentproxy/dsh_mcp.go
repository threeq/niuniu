package agentproxy

// DSH MCP + scene-prompt integration (design §9).
//
// DSH consumes MCP servers as a client and receives them at session/new, so the
// host must materialise the same set the Claude path writes into .mcp.json:
// niuniu-mcp plus any scene-projected / hand-edited servers. Scene prompt
// fragments are already written into the workspace's instruction markdown; DSH
// additionally needs them on the FIRST turn, because the ACP runtime does not
// reload the file into an in-flight session.
//
// The helpers here are deliberately side-effect-light so the T7 runtime
// (dsh_backend_exec.go) can call them from getOrStartDSHBackend:
//
//	servers, failOnStartup, prefix := s.dshRuntimeMcp(ctx, workDir)
//	opts := dshbackend.Options{..., McpServers: servers,
//	    FailOnMcpStartup: failOnStartup, PromptPrefix: prefix}

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/config"
)

// dshMcpDegradedReporter is implemented by backends that can report a survived
// MCP startup failure (agentbackend/dsh.Backend). It is an interface so the
// host's banner path is testable without spawning a real DSH process.
type dshMcpDegradedReporter interface {
	McpStartupError() error
}

// Scene prompt fragments are written by the scene projector between these
// markers (service/scene_projection.go). Keep the strings in sync; agentproxy
// cannot import service (it would create an import cycle).
const (
	dshSceneFragmentBegin = "<!-- BEGIN niuniu scene fragments -->"
	dshSceneFragmentEnd   = "<!-- END niuniu scene fragments -->"
)

// dshRuntimeMcp resolves the three DSH-specific inputs that come from the
// workspace projection: MCP servers, the autohost MCP-failure policy, and the
// one-time scene prompt prefix.
func (s *WorkspaceSession) dshRuntimeMcp(ctx context.Context, workDir string) ([]dshbackend.McpServer, bool, string) {
	servers := s.dshMcpServers(ctx, workDir)
	failOnStartup := false
	if s.q != nil {
		failOnStartup = s.readPermissionMode(ctx) == AutohostMode
	}
	return servers, failOnStartup, dshScenePromptPrefix(workDir)
}

// dshMcpServers returns niuniu-mcp plus scene-projected servers. A scene server
// with an unsupported transport (SSE) is logged and omitted; it must not take
// down the whole session before Start can apply the degradation policy.
func (s *WorkspaceSession) dshMcpServers(ctx context.Context, workDir string) []dshbackend.McpServer {
	if s.mcpWriter == nil || s.q == nil {
		return nil
	}

	projectID, _ := s.q.GetProjectIDForWorkspace(ctx, s.workspaceID)
	opts := config.MCPGenerateOptions{
		ProjectID:    projectID,
		WorkspaceID:  s.workspaceID,
		InboxDir:     filepath.Join(workDir, ".team", "inboxes"),
		SessionToken: s.sessionToken,
	}

	var out []dshbackend.McpServer
	niuniuName := ""
	if entry, err := s.mcpWriter.NiuniuMcpServer(opts); err != nil {
		slog.Warn("dsh: niuniu-mcp server resolution failed (scene MCP may still be available)",
			"workspaceID", s.workspaceID, "err", err)
	} else {
		niuniuName = entry.Name
		out = append(out, dshbackend.McpServer{
			Name:    entry.Name,
			Command: entry.Command,
			Args:    entry.Args,
			Env:     entry.Env,
		})
	}

	// Regenerate .mcp.json with nil extras: this preserves scene-projected and
	// hand-edited servers while refreshing the niuniu token/base URL. The file is
	// then the single source for the scene half of the DSH MCP set.
	if _, err := s.mcpWriter.Generate(workDir, opts, nil, ""); err != nil {
		slog.Warn("dsh: regenerate .mcp.json failed; using the existing scene MCP set",
			"workspaceID", s.workspaceID, "err", err)
	}

	extras, rejected := dshMcpServersFromFile(filepath.Join(workDir, ".mcp.json"))
	for _, name := range rejected {
		slog.Warn("dsh: scene MCP server rejected", "workspaceID", s.workspaceID, "server", name)
	}
	for _, server := range extras {
		if niuniuName != "" && server.Name == niuniuName {
			continue
		}
		out = append(out, server)
	}

	// Validate the merged set once more: an invalid niuniu entry (e.g. binary
	// path empty) should degrade the whole set to a clear error at Start, not a
	// malformed wire payload. Drop the offending scene entry and keep the rest.
	valid := out[:0]
	for _, server := range out {
		if err := dshbackend.ValidateMcpServers([]dshbackend.McpServer{server}); err != nil {
			slog.Warn("dsh: MCP server dropped before session/new", "server", server.Name, "err", err)
			continue
		}
		valid = append(valid, server)
	}
	return valid
}

// dshMcpServersFromFile parses the scene-projected .mcp.json into DSH server
// entries. Rejected names are returned for logging; a single bad entry never
// blocks the rest.
func dshMcpServersFromFile(path string) ([]dshbackend.McpServer, []string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		slog.Warn("dsh: parse .mcp.json failed", "path", path, "err", err)
		return nil, nil
	}

	var out []dshbackend.McpServer
	var rejected []string
	for name, cfg := range doc.MCPServers {
		server, ok := parseMcpJSONServer(name, cfg)
		if !ok {
			rejected = append(rejected, name)
			continue
		}
		out = append(out, server)
	}
	return out, rejected
}

// parseMcpJSONServer converts one Claude-style MCP entry into the ACP shape.
// Both `type` and `transport` are honoured; SSE is returned as not-ok so the
// caller can surface it as rejected (design §9.1: SSE unsupported).
func parseMcpJSONServer(name string, cfg map[string]any) (dshbackend.McpServer, bool) {
	if name == "" || len(cfg) == 0 {
		return dshbackend.McpServer{}, false
	}
	transport := strings.ToLower(strings.TrimSpace(firstString(cfg["transport"], cfg["type"])))
	url := strings.TrimSpace(asString(cfg["url"]))
	command := strings.TrimSpace(asString(cfg["command"]))
	if transport == dshbackend.McpTransportSSE {
		return dshbackend.McpServer{}, false
	}
	if transport == "" {
		if url != "" {
			transport = dshbackend.McpTransportHTTP
		} else if command != "" {
			transport = dshbackend.McpTransportStdio
		}
	}

	server := dshbackend.McpServer{
		Name:    name,
		Command: command,
		URL:     url,
		Type:    transport,
		Args:    asStringSlice(cfg["args"]),
		Env:     asStringMap(cfg["env"]),
		Headers: asStringMap(cfg["headers"]),
	}
	if err := dshbackend.ValidateMcpServers([]dshbackend.McpServer{server}); err != nil {
		return dshbackend.McpServer{}, false
	}
	return server, true
}

// dshScenePromptPrefix returns the niuniu scene fragment from the workspace's
// instruction markdown (CLAUDE.md, then AGENTS.md). Empty when no scene prompt
// was projected.
func dshScenePromptPrefix(workDir string) string {
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		raw, err := os.ReadFile(filepath.Join(workDir, name))
		if err != nil {
			continue
		}
		text := string(raw)
		start := strings.Index(text, dshSceneFragmentBegin)
		if start < 0 {
			continue
		}
		text = text[start+len(dshSceneFragmentBegin):]
		if end := strings.Index(text, dshSceneFragmentEnd); end >= 0 {
			text = text[:end]
		}
		if frag := strings.TrimSpace(text); frag != "" {
			return frag
		}
	}
	return ""
}

// dshMcpDegradedNotice is the banner text the runtime broadcasts when DSH
// started without its configured MCP servers.
func dshMcpDegradedNotice(err error) string {
	return dshbackend.McpDegradedBanner(err)
}

// dshResumeFallbackNotice is the banner text the runtime broadcasts when a
// requested DSH session could not be resumed and a fresh one was opened.
func dshResumeFallbackNotice(err error) string {
	return dshbackend.ResumeFallbackBanner(err)
}

// broadcastDSHMcpDegraded emits the degraded-mode banner when be reports that
// it started without its configured MCP servers. Returns true when a banner was
// emitted.
func (s *WorkspaceSession) broadcastDSHMcpDegraded(ctx context.Context, msgId string, be any) bool {
	reporter, ok := be.(dshMcpDegradedReporter)
	if !ok {
		return false
	}
	err := reporter.McpStartupError()
	if err == nil {
		return false
	}
	s.persistAndBroadcast(ctx,
		NewOutputEvent(EventSystemInfo, dshMcpDegradedNotice(err), msgId, "system", s.workspaceID),
		0)
	return true
}

// asString converts a JSON scalar to a string ("" when absent/non-scalar).
func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	default:
		return ""
	}
}

func firstString(vals ...any) string {
	for _, v := range vals {
		if s := strings.TrimSpace(asString(v)); s != "" {
			return s
		}
	}
	return ""
}

// asStringSlice accepts the JSON array form used by args.
func asStringSlice(v any) []string {
	switch vals := v.(type) {
	case []string:
		return vals
	case []any:
		out := make([]string, 0, len(vals))
		for _, item := range vals {
			if s := asString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// asStringMap accepts both ACP's [{name,value}] arrays and Claude's object
// form for env/headers.
func asStringMap(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if s := asString(val); s != "" {
				out[k] = s
			}
		}
		return out
	case []any:
		out := make(map[string]string, len(m))
		for _, item := range m {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := asString(entry["name"])
			if name == "" {
				continue
			}
			out[name] = asString(entry["value"])
		}
		return out
	default:
		return nil
	}
}
