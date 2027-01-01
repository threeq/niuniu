package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/config"
)

// mcpWorkspaceConfig is the per-session MCP projection snapshot delivered in
// JobStartPayload. Kept in memory only.
type mcpWorkspaceConfig struct {
	token         string
	disableGroups []string
	enableGroups  []string
	extras        map[string]map[string]any
}

// nodeMCPWriter implements agentproxy.MCPConfigWriter for the node runtime. It
// points niuniu-mcp at the control-plane URL configured for this node and uses
// the per-job MCP token / scene tool-group snapshot delivered by the control
// plane.
type nodeMCPWriter struct {
	e *Executor
}

var _ agentproxy.MCPConfigWriter = (*nodeMCPWriter)(nil)

func (w *nodeMCPWriter) cfgFor(wsID int64) mcpWorkspaceConfig {
	w.e.mu.Lock()
	defer w.e.mu.Unlock()
	return w.e.mcpCfg[wsID]
}

func (w *nodeMCPWriter) args(wsID int64, opts config.MCPGenerateOptions) []string {
	cfg := w.cfgFor(wsID)
	args := []string{"--api-base", w.e.serverURL}
	if opts.ProjectID > 0 {
		args = append(args, "--project-id", strconv.FormatInt(opts.ProjectID, 10))
	}
	if opts.WorkspaceID > 0 {
		args = append(args, "--workspace-id", strconv.FormatInt(opts.WorkspaceID, 10))
	}
	if opts.InboxDir != "" {
		args = append(args, "--inbox-dir", opts.InboxDir)
	}
	if opts.AgentName != "" && opts.AgentName != "agent" {
		args = append(args, "--agent-name", opts.AgentName)
	}
	disable := opts.DisableToolGroups
	if len(disable) == 0 {
		disable = cfg.disableGroups
	}
	if len(disable) > 0 {
		args = append(args, "--disable-tool-groups", strings.Join(disable, ","))
	}
	enable := opts.EnableToolGroups
	if len(enable) == 0 {
		enable = cfg.enableGroups
	}
	if len(enable) > 0 {
		args = append(args, "--enable-tool-groups", strings.Join(enable, ","))
	}
	return args
}

func (w *nodeMCPWriter) entry(wsID int64, opts config.MCPGenerateOptions) map[string]any {
	cfg := w.cfgFor(wsID)
	token := opts.SessionToken
	if token == "" {
		token = cfg.token
	}
	ent := map[string]any{
		"command": w.e.resolveMCPBin(),
		"args":    w.args(wsID, opts),
	}
	if token != "" {
		ent["env"] = map[string]string{"NIUNIU_MCP_TOKEN": token}
	}
	return ent
}

func (w *nodeMCPWriter) Generate(wsPath string, opts config.MCPGenerateOptions, extras []string, configDir string) (*agentproxy.MCPGenerateResult, error) {
	res := &agentproxy.MCPGenerateResult{WrittenServers: []string{"niuniu"}}
	servers := map[string]any{"niuniu": w.entry(opts.WorkspaceID, opts)}
	// Preserve existing non-niuniu servers (e.g. scene-projected inline entries).
	if b, err := os.ReadFile(filepath.Join(wsPath, ".mcp.json")); err == nil {
		var doc struct {
			MCPServers map[string]map[string]any `json:"mcpServers"`
		}
		if json.Unmarshal(b, &doc) == nil {
			for name, cfg := range doc.MCPServers {
				if name == "" || name == "niuniu" || len(cfg) == 0 {
					continue
				}
				servers[name] = cfg
			}
		}
	}
	cfg := w.cfgFor(opts.WorkspaceID)
	extraServers := map[string]map[string]any{}
	for k, v := range cfg.extras {
		extraServers[k] = v
	}
	for k, v := range opts.ExtraMCPServers {
		extraServers[k] = v
	}
	for name, def := range extraServers {
		if name == "" || name == "niuniu" || len(def) == 0 {
			continue
		}
		if _, exists := servers[name]; !exists {
			res.WrittenServers = append(res.WrittenServers, name)
		}
		servers[name] = def
	}
	doc := map[string]any{"mcpServers": servers}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(wsPath, 0o755); err != nil {
		return nil, err
	}
	target := filepath.Join(wsPath, ".mcp.json")
	tmp := target + ".tmp-node"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return res, nil
}

func (w *nodeMCPWriter) GenerateClaudeSettings(wsPath string) error {
	// Node workspaces do not install Claude hooks; ensure the settings dir exists
	// so the CLI can persist its own config without failing.
	return os.MkdirAll(filepath.Join(wsPath, ".claude"), 0o755)
}

func (w *nodeMCPWriter) GenerateCodexConfigToml(wsPath string, opts config.MCPGenerateOptions) error {
	if err := os.MkdirAll(filepath.Join(wsPath, ".codex"), 0o755); err != nil {
		return err
	}
	ent := w.entry(opts.WorkspaceID, opts)
	var sb strings.Builder
	fmt.Fprintf(&sb, "[mcp_servers.niuniu]\ncommand = %s\nargs = %s\n", strconv.Quote(fmt.Sprint(ent["command"])), tomlArgs(ent["args"]))
	if env, ok := ent["env"].(map[string]string); ok && len(env) > 0 {
		sb.WriteString("\n[mcp_servers.niuniu.env]\n")
		for k, v := range env {
			fmt.Fprintf(&sb, "%s = %s\n", k, strconv.Quote(v))
		}
	}
	cfg := w.cfgFor(opts.WorkspaceID)
	for name, def := range cfg.extras {
		cmd, _ := def["command"].(string)
		if name == "" || name == "niuniu" || cmd == "" {
			continue
		}
		fmt.Fprintf(&sb, "\n[mcp_servers.%s]\ncommand = %s\nargs = %s\n", name, strconv.Quote(cmd), tomlArgs(def["args"]))
	}
	return os.WriteFile(filepath.Join(wsPath, ".codex", "config.toml"), []byte(sb.String()), 0o644)
}

func (w *nodeMCPWriter) GenerateCodexConfigArgs(opts config.MCPGenerateOptions) ([]string, error) {
	ent := w.entry(opts.WorkspaceID, opts)
	out := []string{
		"--config", "mcp_servers.niuniu.command=" + strconv.Quote(fmt.Sprint(ent["command"])),
		"--config", "mcp_servers.niuniu.args=" + tomlArgs(ent["args"]),
	}
	if env, ok := ent["env"].(map[string]string); ok && env["NIUNIU_MCP_TOKEN"] != "" {
		out = append(out, "--config", "mcp_servers.niuniu.env.NIUNIU_MCP_TOKEN="+strconv.Quote(env["NIUNIU_MCP_TOKEN"]))
	}
	if opts.CodexApprovalPolicy != "" {
		out = append(out, "--config", "approval_policy="+strconv.Quote(opts.CodexApprovalPolicy))
	}
	return out, nil
}

func (w *nodeMCPWriter) NiuniuMcpServer(opts config.MCPGenerateOptions) (config.McpServerEntry, error) {
	ent := w.entry(opts.WorkspaceID, opts)
	out := config.McpServerEntry{
		Name:    "niuniu",
		Command: fmt.Sprint(ent["command"]),
		Args:    ent["args"].([]string),
	}
	if env, ok := ent["env"].(map[string]string); ok && len(env) > 0 {
		out.Env = env
	}
	return out, nil
}

func (w *nodeMCPWriter) WriteJSONMCPServer(path string, opts config.MCPGenerateOptions) error {
	doc := map[string]any{}
	if b, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		_ = json.Unmarshal(b, &doc)
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers["niuniu"] = w.entry(opts.WorkspaceID, opts)
	doc["mcpServers"] = servers
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func (w *nodeMCPWriter) SetWorkspaceKBReadonly(string, []string) error { return nil }

func tomlArgs(v any) string {
	args, _ := v.([]string)
	parts := make([]string, 0, len(args))
	for _, a := range args {
		parts = append(parts, strconv.Quote(a))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
