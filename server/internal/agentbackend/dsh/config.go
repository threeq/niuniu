// Package dsh generates the per-workspace DeepSeek Harness home directory:
// an isolated DSH_HOME, a home-level cordis.patch.yml carrying provider
// configuration, and the environment slice injected into the DSH child process.
//
// Generation is all-or-nothing: inputs are validated before any directory or
// file is created, so a failed generation never leaves a half-written home the
// caller could accidentally start. Credentials are never written here — they
// only travel through HomePaths.Env as NIUNIU_DSH_KEY_P<id> variables.
package dsh

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

// HomeOptions describes one workspace's DSH home.
//
// BaseDir is the owner-scoped data directory (e.g. OwnerRef.Root(dataDir),
// ~/.niuniu/users/<owner>). GenerateHome creates BaseDir/dsh/<WorkspaceID>/ so
// every workspace gets a private home and state/bridge tree.
type HomeOptions struct {
	WorkspaceID int64
	BaseDir     string
	Providers   []sceneenv.DSHProvider
	// Fallback is the ordered provider chain (names such as "niuniu-p12").
	// Empty means "use Providers in order" so the patch is always complete.
	Fallback []string
	// BridgePath is the niuniu-dsh-bridge plugin source. It is recorded in the
	// child env as NIUNIU_DSH_BRIDGE; empty falls back to the generated bridge
	// directory.
	BridgePath string
}

// HomePaths are the absolute paths of a generated home plus the values the
// child process needs. The unexported fields let Env emit only the providers
// that actually exist in this home and the matching fallback chain without
// widening the public shape.
type HomePaths struct {
	Home      string
	State     string
	PatchFile string
	BridgeDir string

	steps       []dshFallbackStep
	bridgeRef   string
	providerIDs []int64
}

// dshFallbackStep is one provider/model slot in NIUNIU_DSH_FALLBACK_CHAIN. The
// bridge accepts explicit pairs, which lets a native deepseek-official primary
// fall back to an llm-pi-ai provider with a different model id.
type dshFallbackStep struct {
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
}

// GenerateHome validates opts, creates the isolated directory tree, and writes
// patch.yml. It returns an error without creating anything when the provider
// set is empty/invalid or the fallback chain references an unknown provider —
// the caller must NOT start DSH on that error.
func GenerateHome(opts HomeOptions) (HomePaths, error) {
	providers, fallback, err := normalizeHomeOptions(opts)
	if err != nil {
		return HomePaths{}, err
	}

	root := WorkspaceHomeRoot(opts.BaseDir, opts.WorkspaceID)
	if abs, aerr := filepath.Abs(root); aerr == nil {
		root = abs
	}
	bridgeRef := opts.BridgePath
	if strings.TrimSpace(bridgeRef) == "" {
		bridgeRef = filepath.Join(root, "bridge")
	}
	paths := HomePaths{
		Home:  filepath.Join(root, "home"),
		State: filepath.Join(root, "state"),
		// DSH composes a profile from its bundle layers, then the profile's own
		// cordis.patch.yml, then the home-level $DSH_HOME/cordis.patch.yml. The
		// provider routes are machine-local, so they belong to the home layer;
		// a patch file outside DSH_HOME is never read.
		PatchFile: filepath.Join(root, "home", "cordis.patch.yml"),
		BridgeDir: filepath.Join(root, "bridge"),
		steps:     fallbackSteps(providers, fallback),
		bridgeRef: bridgeRef,
	}
	for _, p := range providers {
		paths.providerIDs = append(paths.providerIDs, p.ID)
	}

	dirs := []string{
		filepath.Join(paths.Home, "profiles", "acp"),
		filepath.Join(paths.Home, "storages"),
		paths.State,
		paths.BridgeDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return HomePaths{}, fmt.Errorf("dsh: generate home for workspace %d: create %s: %w", opts.WorkspaceID, dir, err)
		}
	}
	// The bridge is mounted as a DSH plugin from the profile directory so DSH's
	// own loader resolves it. A missing source keeps DSH runnable without the
	// bridge; a broken copy fails generation instead of starting a half-home.
	bridgeSource := strings.TrimSpace(opts.BridgePath)
	if bridgeSource == "" {
		bridgeSource = FindBridgeSource()
	}
	if _, err := InstallBridge(bridgeSource, filepath.Join(paths.Home, "profiles", "acp")); err != nil {
		return HomePaths{}, fmt.Errorf("dsh: generate home for workspace %d: %w", opts.WorkspaceID, err)
	}

	raw, err := renderPatch(providers)
	if err != nil {
		return HomePaths{}, fmt.Errorf("dsh: generate home for workspace %d: render patch: %w", opts.WorkspaceID, err)
	}
	// 0600: patch.yml contains no secrets, but it does describe credentials by
	// env-var name; keep it private to the owner anyway.
	if err := os.WriteFile(paths.PatchFile, raw, 0o600); err != nil {
		return HomePaths{}, fmt.Errorf("dsh: generate home for workspace %d: write %s: %w", opts.WorkspaceID, paths.PatchFile, err)
	}
	return paths, nil
}

// WorkspaceHomeRoot is the per-workspace DSH data root: <BaseDir>/dsh/<id>/.
// It holds home/, state/, bridge/ and patch.yml, and is deliberately outside
// the workspace file tree so it never pollutes the checkout.
func WorkspaceHomeRoot(baseDir string, workspaceID int64) string {
	return filepath.Join(baseDir, "dsh", strconv.FormatInt(workspaceID, 10))
}

// RemoveWorkspaceHome deletes one workspace's DSH home tree (home/, state/,
// bridge/, patch.yml) and nothing else. Workspace deletion calls this; archive
// does NOT (archive only stops the process and keeps the data for resume).
// Missing directories are success, mirroring os.RemoveAll.
func RemoveWorkspaceHome(baseDir string, workspaceID int64) error {
	if strings.TrimSpace(baseDir) == "" {
		return errors.New("dsh: remove workspace home: empty base dir")
	}
	if workspaceID <= 0 {
		return fmt.Errorf("dsh: remove workspace home: invalid workspace id %d", workspaceID)
	}
	root := WorkspaceHomeRoot(baseDir, workspaceID)
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("dsh: remove workspace home %s: %w", root, err)
	}
	return nil
}

// Env returns the environment slice for the DSH child process. keys maps a
// provider id to its resolved API key; only providers present in this home are
// emitted, each under its own NIUNIU_DSH_KEY_P<id> variable. An empty/missing
// key is omitted rather than injected as an empty credential, so DSH fails
// loudly on the provider instead of silently sending an unauthenticated call.
func (p HomePaths) Env(keys map[int64]string) []string {
	env := []string{
		"DSH_HOME=" + p.Home,
		"NIUNIU_DSH_STATE=" + p.State,
		"NIUNIU_DSH_BRIDGE=" + p.bridgeRef,
	}
	if len(p.steps) > 0 {
		if raw, err := json.Marshal(p.steps); err == nil {
			env = append(env, "NIUNIU_DSH_FALLBACK_CHAIN="+string(raw))
		}
	}

	ids := p.providerIDs
	if len(ids) == 0 {
		// HomePaths built by hand (e.g. tests) has no provider list; emit every
		// supplied key so the method stays useful in isolation.
		ids = make([]int64, 0, len(keys))
		for id := range keys {
			ids = append(ids, id)
		}
	}
	sorted := append([]int64(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	for _, id := range sorted {
		if key := keys[id]; key != "" {
			env = append(env, "NIUNIU_DSH_KEY_P"+strconv.FormatInt(id, 10)+"="+key)
		}
	}
	return env
}

// normalizeHomeOptions validates the generation inputs and returns normalized
// provider entries plus a complete, de-duplicated fallback chain.
func normalizeHomeOptions(opts HomeOptions) ([]sceneenv.DSHProvider, []string, error) {
	if opts.WorkspaceID <= 0 {
		return nil, nil, fmt.Errorf("dsh: generate home: invalid workspace id %d", opts.WorkspaceID)
	}
	if strings.TrimSpace(opts.BaseDir) == "" {
		return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: base dir is empty", opts.WorkspaceID)
	}
	if len(opts.Providers) == 0 {
		return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: no usable providers", opts.WorkspaceID)
	}

	providers := make([]sceneenv.DSHProvider, 0, len(opts.Providers))
	known := make(map[string]int64, len(opts.Providers))
	for _, p := range opts.Providers {
		if p.ID <= 0 {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: provider id must be > 0", opts.WorkspaceID)
		}
		if strings.TrimSpace(p.Route) == "" {
			p.Route = sceneenv.DSHProviderName(p.ID)
		}
		name := p.Route
		if prev, dup := known[name]; dup {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: duplicate provider route %s (ids %d and %d)", opts.WorkspaceID, name, prev, p.ID)
		}
		if strings.TrimSpace(p.API) == "" {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: provider %s has no api protocol", opts.WorkspaceID, name)
		}
		if strings.TrimSpace(p.BaseURL) == "" {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: provider %s has no base url for %s", opts.WorkspaceID, name, p.API)
		}
		if strings.TrimSpace(p.ModelID) == "" {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: provider %s has no model id", opts.WorkspaceID, name)
		}
		if strings.TrimSpace(p.DisplayName) == "" {
			p.DisplayName = name
		}
		if strings.TrimSpace(p.ModelName) == "" {
			p.ModelName = p.ModelID
		}
		if p.ContextWindow <= 0 {
			if p.Native {
				p.ContextWindow = sceneenv.DSHDeepSeekContextWindow
			} else {
				p.ContextWindow = sceneenv.DSHDefaultContextWindow
			}
		}
		if p.MaxTokens <= 0 && !p.Native {
			p.MaxTokens = sceneenv.DSHDefaultMaxTokens
		}
		known[name] = p.ID
		providers = append(providers, p)
	}

	fallback := opts.Fallback
	if len(fallback) == 0 {
		fallback = make([]string, 0, len(providers))
		for _, p := range providers {
			fallback = append(fallback, p.Route)
		}
	}
	seen := make(map[string]struct{}, len(fallback))
	chain := make([]string, 0, len(fallback))
	for _, member := range fallback {
		member = strings.TrimSpace(member)
		if member == "" {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: empty fallback member", opts.WorkspaceID)
		}
		if _, ok := providerByName(providers, member); !ok {
			return nil, nil, fmt.Errorf("dsh: generate home for workspace %d: fallback member %s is not a generated provider", opts.WorkspaceID, member)
		}
		if _, dup := seen[member]; dup {
			continue
		}
		seen[member] = struct{}{}
		chain = append(chain, member)
	}
	return providers, chain, nil
}

func providerByName(providers []sceneenv.DSHProvider, name string) (sceneenv.DSHProvider, bool) {
	for _, p := range providers {
		if p.Route == name {
			return p, true
		}
	}
	return sceneenv.DSHProvider{}, false
}

// fallbackSteps resolves the validated route chain into the explicit
// provider/model pairs the bridge consumes.
func fallbackSteps(providers []sceneenv.DSHProvider, chain []string) []dshFallbackStep {
	byRoute := make(map[string]sceneenv.DSHProvider, len(providers))
	for _, p := range providers {
		byRoute[p.Route] = p
	}
	steps := make([]dshFallbackStep, 0, len(chain))
	for _, route := range chain {
		p, ok := byRoute[route]
		if !ok {
			continue
		}
		steps = append(steps, dshFallbackStep{ProviderID: route, ModelID: p.ModelID})
	}
	return steps
}

// patchDocument is a DSH patch layer: an array of entries, each addressing one
// row of the composed config tree by id.
type patchDocument []patchEntry

type patchEntry struct {
	ID     string `yaml:"id"`
	Name   string `yaml:"name,omitempty"`
	Config any    `yaml:"config"`
}

// patchPiAIConfig configures the generic multi-provider adapter for every
// provider that is not the single native DeepSeek route.
type patchPiAIConfig struct {
	Providers map[string]patchPiAIProvider `yaml:"providers"`
}

type patchPiAIProvider struct {
	DisplayName string       `yaml:"displayName"`
	APIKeyEnv   string       `yaml:"apiKeyEnv"`
	API         string       `yaml:"api"`
	BaseURL     string       `yaml:"baseURL"`
	Models      []patchModel `yaml:"models"`
}

type patchModel struct {
	ID            string `yaml:"id"`
	Name          string `yaml:"name"`
	ContextWindow int64  `yaml:"contextWindow"`
	MaxTokens     int64  `yaml:"maxTokens"`
}

// patchDeepSeekConfig configures the native llm-deepseek adapter for the
// official DeepSeek endpoint. Leaving reasoningEffort/maxTokens unset keeps
// DSH's native defaults (thinking high, 256k output). The model entry opts into
// the prefix-preserving prompt/tool updates that make DeepSeek's context cache
// effective.
type patchDeepSeekConfig struct {
	APIKeyEnv string               `yaml:"apiKeyEnv"`
	BaseURL   string               `yaml:"baseURL"`
	Models    []patchDeepSeekModel `yaml:"models"`
}

type patchDeepSeekModel struct {
	ID                 string `yaml:"id"`
	Name               string `yaml:"name,omitempty"`
	ContextWindow      int64  `yaml:"contextWindow,omitempty"`
	SystemPromptUpdate string `yaml:"systemPromptUpdate,omitempty"`
	ToolUpdate         string `yaml:"toolUpdate,omitempty"`
}

// patchACPConfig points the shipped ACP session default at the native DeepSeek
// model. The bundle hardcodes deepseek-v4-flash, which our single-entry catalog
// may not include; without this, session/new would create a session whose
// default model is absent from the route.
type patchACPConfig struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

// renderPatch produces the home-level cordis.patch.yml. It never receives a
// key: apiKeyEnv names the environment variable only. The fallback chain is
// not a DSH config field — it travels to the bridge as
// NIUNIU_DSH_FALLBACK_CHAIN instead.
func renderPatch(providers []sceneenv.DSHProvider) ([]byte, error) {
	doc := patchDocument{}
	piAI := patchPiAIConfig{Providers: make(map[string]patchPiAIProvider, len(providers))}
	var native *sceneenv.DSHProvider
	for _, p := range providers {
		if p.Native {
			provider := p
			native = &provider
			continue
		}
		piAI.Providers[p.Route] = patchPiAIProvider{
			DisplayName: p.DisplayName,
			APIKeyEnv:   "NIUNIU_DSH_KEY_P" + strconv.FormatInt(p.ID, 10),
			API:         p.API,
			BaseURL:     p.BaseURL,
			Models: []patchModel{{
				ID:            p.ModelID,
				Name:          p.ModelName,
				ContextWindow: p.ContextWindow,
				MaxTokens:     p.MaxTokens,
			}},
		}
	}
	if len(piAI.Providers) > 0 {
		doc = append(doc, patchEntry{ID: "llm-pi-ai", Config: piAI})
	}
	if native != nil {
		doc = append(doc, patchEntry{
			ID:   "llm-deepseek",
			Name: "@deepseek-ai/dsh-llm-deepseek-api-key",
			Config: patchDeepSeekConfig{
				APIKeyEnv: "NIUNIU_DSH_KEY_P" + strconv.FormatInt(native.ID, 10),
				BaseURL:   native.BaseURL,
				Models: []patchDeepSeekModel{{
					ID:                 native.ModelID,
					Name:               native.ModelName,
					ContextWindow:      native.ContextWindow,
					SystemPromptUpdate: "in-history",
					ToolUpdate:         "addition-only",
				}},
			},
		})
		doc = append(doc, patchEntry{
			ID: "acp",
			Config: patchACPConfig{
				Provider: sceneenv.DSHDeepSeekOfficialRoute,
				Model:    native.ModelID,
			},
		})
	}

	var buf bytes.Buffer
	buf.WriteString("# Generated by niuniu — credentials are injected via NIUNIU_DSH_KEY_P<id> env vars, never stored here.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
