package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	nodeSnapshotMCPTokenTTL = 24 * time.Hour
	nodeSnapshotMaxFileSize = 512 * 1024
)

var ErrProviderUnavailable = errors.New("provider unresolvable for remote task")

// loadProjectRepos returns the project's default repositories as node repo
// specs (using the project/repo default branch).
func (e *NodeExecutionService) loadProjectRepos(ctx context.Context, projectID int64) ([]node.JobRepoSpec, error) {
	if projectID <= 0 || e.q == nil {
		return nil, nil
	}
	rows, err := e.q.ListProjectRepositories(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]node.JobRepoSpec, 0, len(rows))
	for _, row := range rows {
		branch := strings.TrimSpace(row.ProjectDefaultBranch)
		if branch == "" && row.RepoDefaultBranch.Valid {
			branch = strings.TrimSpace(row.RepoDefaultBranch.String)
		}
		if branch == "" {
			branch = "main"
		}
		out = append(out, node.JobRepoSpec{
			RepositoryID: row.RepositoryID,
			Name:         row.Name,
			RemoteURL:    strings.TrimSpace(row.GitRemote.String),
			Branch:       branch,
			BaseBranch:   branch,
		})
	}
	return out, nil
}

// repoRequirements converts project repos into selector requirements.
func repoRequirements(repos []node.JobRepoSpec) []RepoRequirement {
	out := make([]RepoRequirement, 0, len(repos))
	for _, r := range repos {
		out = append(out, RepoRequirement{RepositoryID: r.RepositoryID, Name: r.Name, RemoteURL: r.RemoteURL})
	}
	return out
}

// sceneToolRequirements derives required node toolchains from scene
// definitions (MCP server commands commonly depend on node/python/go/git).
func sceneToolRequirementsFromDefs(defs []*SceneDefinition) []string {
	req := map[string]bool{}
	for _, def := range defs {
		if def == nil {
			continue
		}
		for _, m := range def.MCP {
			for _, tool := range toolchainForCommand(m.Config["command"]) {
				req[tool] = true
			}
		}
	}
	out := make([]string, 0, len(req))
	for t := range req {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func sceneToolRequirementsFromProjection(proj *Projection) []string {
	if proj == nil {
		return nil
	}
	req := map[string]bool{}
	for _, cfg := range proj.MCPConfigs {
		for _, tool := range toolchainForCommand(cfg["command"]) {
			req[tool] = true
		}
	}
	out := make([]string, 0, len(req))
	for t := range req {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func toolchainForCommand(raw any) []string {
	cmd, _ := raw.(string)
	base := strings.ToLower(filepath.Base(strings.TrimSpace(cmd)))
	switch base {
	case "npx", "node", "npm", "pnpm", "yarn":
		return []string{"node"}
	case "python", "python3", "uv", "uvx":
		return []string{"python3"}
	case "go", "gopls", "go-vet":
		return []string{"go"}
	case "git":
		return []string{"git"}
	case "docker":
		return []string{"docker"}
	default:
		return nil
	}
}

// taskMetadataNodeRequirements extracts optional selection requirements from
// task metadata: required_labels (array of strings), require_gpu (bool) and
// required_toolchains (array of strings).
func taskMetadataNodeRequirements(metadata string) (labels []string, requireGPU bool, toolchains []string) {
	if strings.TrimSpace(metadata) == "" {
		return nil, false, nil
	}
	var obj map[string]any
	if json.Unmarshal([]byte(metadata), &obj) != nil {
		return nil, false, nil
	}
	readStrings := func(key string) []string {
		raw, ok := obj[key]
		if !ok {
			return nil
		}
		switch v := raw.(type) {
		case []any:
			out := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		case []string:
			return append([]string(nil), v...)
		}
		return nil
	}
	labels = readStrings("required_labels")
	toolchains = readStrings("required_toolchains")
	if v, ok := obj["require_gpu"].(bool); ok {
		requireGPU = v
	}
	return labels, requireGPU, toolchains
}

// BuildJobSnapshot builds the self-contained execution snapshot for ws. It
// resolves the project repositories, selected scene projection (skills,
// sub-agents, prompt fragments, env presets), the effective env (including
// ephemeral Provider credentials) and a control-plane-issued MCP session
// token. Provider secrets only ever appear in payload.Env, never in Files or
// persisted control-plane state.
func (e *NodeExecutionService) BuildJobSnapshot(ctx context.Context, jobID string, ws store.Session, runID int64, prompt, attachments string) (*node.JobStartPayload, error) {
	owner := OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}
	cliType := strings.ToLower(strings.TrimSpace(ws.CliType))
	if cliType == "" {
		cliType = "claude"
	}
	projectID := int64(0)
	if ws.ProjectID.Valid {
		projectID = ws.ProjectID.Int64
	}
	botID := int64(0)
	if ws.BotID.Valid {
		botID = ws.BotID.Int64
	}

	kind := "agent"
	if ws.Kind == SessionKindMain {
		kind = "main"
	}

	var botSettings string
	if botID > 0 && e.q != nil {
		if bot, err := e.q.GetBot(ctx, botID); err == nil {
			botSettings = bot.Settings
		}
	}

	// Provider availability check: when a provider binding is configured it
	// must resolve to an active provider; otherwise the task cannot run.
	providerBound := (ws.EnvProviderID.Valid && ws.EnvProviderID.Int64 > 0) || strings.TrimSpace(ws.EnvProviderGroup) != ""
	if providerBound {
		if _, ok := sceneenv.ActiveProvider(ctx, e.q, ws.ID); !ok {
			return nil, fmt.Errorf("%w: bound provider/group has no usable member", ErrProviderUnavailable)
		}
	}

	envRows, err := sceneenv.Resolve(ctx, e.q, ws.ID)
	if err != nil {
		return nil, fmt.Errorf("resolve task env: %w", err)
	}
	env := make(map[string]string, len(envRows)+1)
	for _, row := range envRows {
		env[row.Key] = row.Value
	}
	permissionMode := strings.TrimSpace(env["NIUNIU_PERMISSION_MODE"])
	if permissionMode == "" {
		permissionMode = botSettingsPermissionMode(botSettings)
	}
	if permissionMode != "" {
		env["NIUNIU_PERMISSION_MODE"] = permissionMode
	}

	repos, err := e.loadProjectRepos(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("load project repositories: %w", err)
	}

	var proj *Projection
	if e.projector != nil {
		if p, perr := e.projector.Recompute(ctx, ws.ID); perr == nil {
			proj = p
		}
	}

	files, err := e.buildSnapshotFiles(ctx, ws, cliType, proj)
	if err != nil {
		return nil, err
	}

	payload := &node.JobStartPayload{
		JobID:           jobID,
		SessionID:       ws.ID,
		RunID:           runID,
		OwnerType:       ws.OwnerType,
		OwnerID:         ws.OwnerID,
		Kind:            kind,
		Title:           ws.Title,
		Prompt:          prompt,
		Attachments:     attachments,
		CliType:         cliType,
		PermissionMode:  permissionMode,
		Language:        ws.Language,
		WorkspaceDir:    fmt.Sprintf("%s-%d/session-%d", owner.Type, owner.ID, ws.ID),
		Repos:           repos,
		Files:           files,
		Env:             env,
		MCPServers:      ws.McpServers,
		ControlPlaneURL: e.controlPlaneURL,
		ProjectID:       projectID,
		BotID:           botID,
	}
	if proj != nil {
		payload.MCPDisableToolGroups = proj.DisableToolGroups
		payload.MCPEnableToolGroups = proj.EnableToolGroups
		if len(proj.MCPConfigs) > 0 {
			payload.MCPExtraServers = proj.MCPConfigs
		}
	}
	if e.mcpSessions != nil {
		token, terr := e.mcpSessions.Create(ctx, ws.ID, nodeSnapshotMCPTokenTTL)
		if terr != nil {
			return nil, fmt.Errorf("issue MCP session token: %w", terr)
		}
		payload.MCPSessionToken = token
	}
	if sceneSel := ws.Metadata; strings.TrimSpace(sceneSel) != "" {
		payload.SceneSelection = sceneSel
	}
	payload.SnapshotDigest = snapshotDigest(payload)
	return payload, nil
}

func snapshotDigest(p *node.JobStartPayload) string {
	h := sha256.New()
	fmt.Fprintf(h, "cli=%s|perm=%s|lang=%s|ws=%s|proj=%d|bot=%d", p.CliType, p.PermissionMode, p.Language, p.WorkspaceDir, p.ProjectID, p.BotID)
	for _, r := range p.Repos {
		fmt.Fprintf(h, "|repo=%d:%s:%s:%s:%s", r.RepositoryID, r.Name, r.RemoteURL, r.Branch, r.BaseBranch)
	}
	for _, f := range p.Files {
		fmt.Fprintf(h, "|file=%s:%d:%s", f.Path, len(f.Content), f.Mode)
		sum := sha256.Sum256([]byte(f.Content))
		h.Write(sum[:])
	}
	fmt.Fprintf(h, "|mcp={%s}|disable=%v|enable=%v", p.MCPServers, p.MCPDisableToolGroups, p.MCPEnableToolGroups)
	return hex.EncodeToString(h.Sum(nil))
}

// buildSnapshotFiles materializes the control-plane workspace context files,
// scene prompt fragment, sub-agents and vendored skills into FileSpecs.
func (e *NodeExecutionService) buildSnapshotFiles(ctx context.Context, ws store.Session, cliType string, proj *Projection) ([]node.JobFileSpec, error) {
	files := map[string]node.JobFileSpec{}
	set := func(rel, content, mode string) {
		rel = filepath.ToSlash(filepath.Clean(rel))
		files[rel] = node.JobFileSpec{Path: rel, Content: content, Mode: mode}
	}

	// 1. Existing control-plane workspace context files (SOUL.md, MEMORY.md,
	//    CLAUDE.md/AGENTS.md, .learnings.generated.md, ...). Only top-level
	//    markdown files are copied to avoid shipping unrelated/secret files.
	if e.dataDir != "" && strings.TrimSpace(ws.Path) != "" {
		wsDir := ws.Path
		if entries, err := os.ReadDir(wsDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				name := entry.Name()
				if !strings.HasSuffix(strings.ToLower(name), ".md") {
					continue
				}
				info, ierr := entry.Info()
				if ierr != nil || info.Size() > nodeSnapshotMaxFileSize {
					continue
				}
				if b, rerr := os.ReadFile(filepath.Join(wsDir, name)); rerr == nil {
					set(name, string(b), "")
				}
			}
		}
	}

	// 2. Scene prompt fragment spliced into CLAUDE.md (and AGENTS.md for codex/dsh).
	if proj != nil {
		if block := proj.RenderCLAUDEMdFragment(); strings.TrimSpace(block) != "" {
			existing := files["CLAUDE.md"].Content
			set("CLAUDE.md", ReplaceOrAppendCLAUDEMdBlock(existing, block), "")
			if cliType == "codex" || cliType == "dsh" {
				existingAgents := files["AGENTS.md"].Content
				set("AGENTS.md", ReplaceOrAppendCLAUDEMdBlock(existingAgents, block), "")
			}
		}
		if len(proj.Assets.Agents) > 0 {
			if target, ok := workspaceAgentTargetFor(cliType); ok {
				owner := OwnerRef{Type: ws.OwnerType, ID: ws.OwnerID}
				for _, ref := range proj.Assets.Agents {
					name := strings.TrimSpace(ref.Name)
					if name == "" {
						continue
					}
					var dirPath, description string
					if err := e.db.QueryRowContext(ctx,
						`SELECT dir_path, description FROM agents WHERE owner_type = ? AND owner_id = ? AND name = ?`,
						owner.Type, owner.ID, name).Scan(&dirPath, &description); err != nil {
						continue
					}
					content, err := os.ReadFile(dirPath)
					if err != nil {
						continue
					}
					managed := target.render(string(content), name, description)
					set(filepath.Join(target.dir, name+target.ext), managed, "")
				}
			}
		}
		if len(proj.Skills) > 0 {
			if relDir, ok := skillDirFor(cliType); ok {
				for _, ref := range proj.Skills {
					name := strings.TrimSpace(ref.Name)
					if !isSafeSkillName(name) {
						continue
					}
					if SkillGlobalEnabled(cliType, name) {
						continue
					}
					src := path.Join(builtinSkillsRoot, name)
					if _, err := fs.Stat(builtinSkillsFS, src); err != nil {
						continue
					}
					_ = fs.WalkDir(builtinSkillsFS, src, func(p string, d fs.DirEntry, err error) error {
						if err != nil || d.IsDir() {
							return nil
						}
						data, rerr := fs.ReadFile(builtinSkillsFS, p)
						if rerr != nil {
							return nil
						}
						rel, _ := filepath.Rel(src, p)
						set(filepath.Join(relDir, name, rel), string(data), "")
						return nil
					})
				}
			}
		}
	}

	out := make([]node.JobFileSpec, 0, len(files))
	for _, f := range files {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ephemeralEnvKeysPresent reports whether env contains at least one
// provider-style credential key (used by tests to assert secrets travel only
// in the ephemeral env map).
func ephemeralEnvKeysPresent(env map[string]string) bool {
	for k := range env {
		switch {
		case strings.HasSuffix(k, "_API_KEY"), strings.HasSuffix(k, "_AUTH_TOKEN"), strings.HasSuffix(k, "_BASE_URL"):
			return true
		}
	}
	return false
}

// snapshotContainsSecret scans all snapshot file contents for a secret value;
// returns the offending path or "" when clean.
func snapshotContainsSecret(p *node.JobStartPayload, secret string) string {
	if secret == "" || p == nil {
		return ""
	}
	for _, f := range p.Files {
		if strings.Contains(f.Content, secret) {
			return f.Path
		}
	}
	return ""
}
