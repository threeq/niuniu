package agentproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	dshbackend "github.com/niuniu-dev/niuniu/internal/agentbackend/dsh"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

// errDSHNoProvider is returned when the workspace has no usable provider for
// DSH. Starting DSH without a provider only produces an opaque failure later
// (prompt-time), so the host fails the turn up front with a readable message.
var errDSHNoProvider = errors.New("dsh: no usable provider bound to this workspace")

// runDSHBackendTurn drives one DSH workspace turn through the reusable
// agentbackend.dsh.Backend (ACP over `dsh --profile acp`), mapping its neutral
// events onto niuniu's proxy-chat model and bridging
// session/request_permission to the permission gate.
//
// DSH is a bidirectional ACP runtime: unlike claude/codex/qwen it never emits
// NDJSON on stdout for the session layer to parse, so Send intercepts TypeDSH
// and calls this instead of the ProcessMode dispatch. Event mapping is shared
// with the niuniu/cursor engines (handleNiuniuEvent / signalGooseTurnDone):
// all of them emit the same chunk-level ACP deltas.
func (s *WorkspaceSession) runDSHBackendTurn(ctx context.Context, workDir, content, msgId string) error {
	// Per-turn budget gate. SendLoop already checks before every turn; this is
	// defense in depth for direct/autohost callers and guarantees DSH is not
	// spawned once the owner's month is used up (design §10.3).
	if s.budgetChecker != nil {
		dec, berr := s.budgetChecker.Check(ctx, s.ownerType, s.ownerID, s.projectID)
		if berr != nil {
			slog.Warn("dsh: model budget check failed (fail-open)",
				"workspaceID", s.workspaceID, "error", berr)
		} else if !dec.Allowed {
			reason := fmt.Sprintf("本月模型 token 已用 %d / %d，请调整预算或等待下月", dec.UsedTokens, dec.LimitTokens)
			err := fmt.Errorf("%w: %s", ErrModelBudgetExceeded, reason)
			slog.Warn("dsh: model budget exceeded — refusing turn",
				"workspaceID", s.workspaceID, "used", dec.UsedTokens, "limit", dec.LimitTokens)
			s.signalGooseTurnDone(ctx, msgId, true, err.Error())
			return err
		}
	}

	// TEST-ONLY seam: assert routing without spawning a real dsh binary.
	if s.dshTurnHook != nil {
		return s.dshTurnHook(ctx, workDir, content, msgId)
	}

	s.markAgentRunning(ctx)
	s.recordActiveProvider(ctx)
	be, err := s.getOrStartDSHBackend(ctx, workDir)
	if err != nil {
		// Startup failures (missing binary, bad profile/patch, no provider) are
		// surfaced as a chat error and turn the workspace into attention via
		// signalGooseTurnDone — the server itself must never crash on them.
		slog.Error("dsh: backend start failed", "workspaceID", s.workspaceID, "workDir", workDir, "err", err)
		errEv := NewOutputEvent(EventError, "Failed to start dsh: "+err.Error(), msgId, "assistant", s.workspaceID)
		s.hub.Broadcast(s.workspaceID, errEv)
		s.signalGooseTurnDone(ctx, msgId, true, err.Error())
		return err
	}

	// Bound a silently-wedged process the same way every other engine does.
	window := s.turnInactivityTimeout
	if window <= 0 {
		window = defaultTurnInactivityTimeout
	}
	// INACTIVITY watchdog (not a hard turn timeout): cancel only when the
	// backend has produced no output for the window AND no tool has been in
	// flight past its grace ceiling.
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchBackendTurnInactivity(s, cancel, turnCtx.Done(), window)

	ch, err := be.Prompt(turnCtx, agentbackend.PromptRequest{Message: content})
	if err != nil {
		slog.Error("dsh: prompt failed", "workspaceID", s.workspaceID, "err", err)
		s.signalGooseTurnDone(ctx, msgId, true, err.Error())
		return err
	}

	var lastErr string
	var reply strings.Builder
	for ev := range ch {
		s.mu.Lock()
		s.lastActivityAt = time.Now() // steady output resets the watchdog clock
		s.mu.Unlock()
		// DSH also speaks chunk-level deltas (like niuniu/cursor), so use the
		// delta-aware mapping: broadcast each chunk, persist aggregated blocks.
		if ev.Type == agentbackend.EventText {
			reply.WriteString(ev.Text)
		}
		s.handleNiuniuEvent(ctx, ev, msgId)
		if ev.Type == agentbackend.EventError {
			lastErr = ev.Error
		}
	}
	// Attribute this turn's bridge usage/switch events. Accounting is
	// best-effort and must never turn a successful prompt into a failure.
	s.ingestDSHTurn(ctx)
	result := strings.TrimSpace(reply.String())
	if lastErr != "" {
		result = lastErr
	}
	s.signalGooseTurnDone(ctx, msgId, lastErr != "", result)
	return nil
}

// getOrStartDSHBackend returns the session's live DSH backend, starting one if
// needed. Exactly one DSH process exists per workspace:
//
//   - a backend whose process exited (crash, watchdog kill, stop) is closed and
//     replaced on the next turn;
//   - a live backend is replaced when the provider snapshot changed (binding,
//     group order, enabled/cooldown membership, resolved key) or when the
//     permission mode now resolves to a different sandbox+approval preset —
//     both are launch-time configuration of the child process, so the fallback
//     chain / sandbox can only be rebuilt by restarting DSH.
func (s *WorkspaceSession) getOrStartDSHBackend(ctx context.Context, workDir string) (agentbackend.Backend, error) {
	s.dshSpawnMu.Lock()
	defer s.dshSpawnMu.Unlock()

	mode := ""
	if s.q != nil {
		mode = s.readPermissionMode(ctx)
	}
	sig, err := s.dshBackendSignature(ctx, mode)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	cached := s.dshBackend
	cachedKey := s.dshBackendKey
	startedMode := s.dshStartedMode
	s.mu.Unlock()

	if cached != nil {
		dead := false
		if dc, ok := cached.(agentbackend.DeadChecker); ok && dc.Dead() {
			dead = true
		}
		restart := dshPermissionRestartNeeded(startedMode, mode) || cachedKey != sig
		if dead || restart {
			if dead {
				slog.Warn("dsh: backend process exited — starting a fresh backend",
					"workspaceID", s.workspaceID)
			} else {
				slog.Info("dsh: provider/permission configuration changed — restarting backend",
					"workspaceID", s.workspaceID,
					"permissionChanged", dshPermissionRestartNeeded(startedMode, mode),
					"chainChanged", cachedKey != sig)
			}
			_ = cached.Close(context.Background())
			s.mu.Lock()
			if s.dshBackend == cached {
				s.dshBackend = nil
				s.dshBackendKey = ""
				s.dshStartedMode = ""
			}
			s.mu.Unlock()
			cached = nil
		}
	}
	if cached != nil {
		return cached, nil
	}

	// TEST-ONLY seam: replace construct+Start while keeping the restart policy
	// above under test.
	if s.dshBackendFactory != nil {
		be, ferr := s.dshBackendFactory(ctx, workDir)
		if ferr != nil {
			return nil, ferr
		}
		s.storeDSHBackend(be, sig, mode)
		return be, nil
	}

	if s.q == nil {
		return nil, errors.New("dsh: workspace store unavailable")
	}
	snap, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	if !ok {
		return nil, errDSHNoProvider
	}
	// Record which env provider owns each route so bridge usage/switch events
	// can be attributed and cooled down. Native DeepSeek routes carry no id in
	// their name; the account route shares the official provider's id.
	routeProviders := make(map[string]int64, len(snap.Providers))
	for _, p := range snap.Providers {
		routeProviders[p.Route] = p.ID
		if p.Native {
			routeProviders[sceneenv.DSHDeepSeekAccountRoute] = p.ID
		}
	}
	s.mu.Lock()
	s.dshProviderIDs = routeProviders
	s.mu.Unlock()
	baseDir, err := s.dshBaseDir()
	if err != nil {
		return nil, err
	}
	settings := s.dshSettings(ctx)
	paths, err := dshbackend.GenerateHome(dshbackend.HomeOptions{
		WorkspaceID: s.workspaceID,
		BaseDir:     baseDir,
		Providers:   snap.Providers,
		Fallback:    snap.Fallback,
		Settings:    settings,
	})
	if err != nil {
		return nil, err
	}

	profile, extraArgs := dshProfileAndArgs(s.dshConfigArgs())
	s.mu.Lock()
	resumeSessionID := s.sessionId
	s.mu.Unlock()

	opts := dshbackend.Options{
		Command:           s.dshCommand(),
		Profile:           profile,
		Args:              extraArgs,
		WorkDir:           workDir,
		Env:               paths.Env(snap.Keys),
		SessionID:         resumeSessionID,
		PermissionMode:    mode,
		ResolvePermission: s.dshPermissionResolver(),
	}
	s.addDSHMcpServers(ctx, workDir, &opts)

	impl := dshbackend.New(opts)
	var be agentbackend.Backend = impl
	if err := be.Start(ctx); err != nil {
		return nil, err
	}
	// Start only created or resumed the ACP session; DSH's shipped acp profile
	// defaults that session to its built-in `deepseek-official` route, which has
	// no niuniu credential. Select the workspace's primary provider/model on the
	// existing session so the turn uses the injected NIUNIU_DSH_KEY_P<id>.
	if err := selectPrimaryDSHModel(ctx, be, snap.Providers[0]); err != nil {
		_ = be.Close(context.Background())
		return nil, err
	}
	if effort := dshEffortSetting(settings); effort != "" {
		// Best-effort: a route that does not expose reasoning_effort keeps its
		// patch-level default instead of failing the turn.
		if rerr := impl.SetReasoningEffort(ctx, effort); rerr != nil {
			slog.Warn("dsh: apply reasoning_effort failed",
				"workspaceID", s.workspaceID, "effort", effort, "err", rerr)
		}
	}

	// MCP startup failure in interactive mode is non-fatal: the backend retried
	// session/new without MCP. Surface the one-time banner so the user knows the
	// kanban/memory tools are unavailable (design §12).
	s.broadcastDSHMcpDegraded(ctx, s.turnMsgID(), be)
	// A requested resume that could not be honoured (missing session / cwd
	// mismatch) leaves a fresh session: tell the user the prior context was
	// not restored (design §7.4 / §12).
	if resumeSessionID != "" && !impl.Resumed() {
		s.persistAndBroadcast(ctx,
			NewOutputEvent(EventSystemInfo, dshResumeFallbackNotice(impl.ResumeError()), s.turnMsgID(), "system", s.workspaceID),
			0)
	}

	// Surface the ACP session id through the normal session-capture path so the
	// SPA and DB agree a session is live and the next turn can resume it.
	if sid := impl.SessionID(); sid != "" {
		s.handleEvent(ctx, ParsedEvent{Type: "system", Subtype: "init", SessionID: sid}, s.turnMsgID())
	}

	s.storeDSHBackend(be, sig, mode)
	return be, nil
}

// dshModelSelector is the optional backend capability that switches the active
// model on an existing session. *dshbackend.Backend implements it; test fakes
// may omit it.
type dshModelSelector interface {
	SetModelRoute(ctx context.Context, route, modelID string) error
}

// selectPrimaryDSHModel applies the workspace's primary provider/model to the
// session Start created or resumed (design §5.5). Never guessing on a mismatch:
// a failure is returned so the turn fails with DSH's offered model list rather
// than prompting on the built-in route and reporting a missing DEEPSEEK_API_KEY.
func selectPrimaryDSHModel(ctx context.Context, be agentbackend.Backend, primary sceneenv.DSHProvider) error {
	sel, ok := be.(dshModelSelector)
	if !ok {
		return nil
	}
	route := primary.Route
	if route == "" {
		route = dshbackend.ProviderTag(primary.ID)
	}
	err := sel.SetModelRoute(ctx, route, primary.ModelID)
	if err == nil {
		return nil
	}
	// An official DeepSeek workspace normally uses the API-key route. If DSH
	// did not offer that pairing but the user is signed in to DSH's own
	// DeepSeek account, use the native account route rather than failing the
	// turn on a missing option.
	if primary.OfficialDeepSeek && errors.Is(err, dshbackend.ErrModelOptionNotFound) {
		if accountErr := sel.SetModelRoute(ctx, sceneenv.DSHDeepSeekAccountRoute, primary.ModelID); accountErr == nil {
			return nil
		}
	}
	return fmt.Errorf("dsh: select model %s on %s: %w", primary.ModelID, route, err)
}

// dshEffortSetting resolves the per-session reasoning level to push through
// ACP. Auto (empty) leaves the generated route default in charge.
func dshEffortSetting(settings dshbackend.Settings) string {
	if settings.Thinking == "disabled" {
		return "off"
	}
	return settings.ReasoningEffort
}

// storeDSHBackend installs a freshly started backend plus the signature it was
// started with. A concurrent winner (two turns raced before dshSpawnMu existed)
// is closed rather than leaked.
func (s *WorkspaceSession) storeDSHBackend(be agentbackend.Backend, sig, mode string) {
	s.mu.Lock()
	if s.dshBackend != nil && s.dshBackend != be {
		stale := s.dshBackend
		s.mu.Unlock()
		_ = stale.Close(context.Background())
		s.mu.Lock()
	}
	s.dshBackend = be
	s.dshBackendKey = sig
	s.dshStartedMode = mode
	s.mu.Unlock()
}

// dshBackendSignature fingerprints everything that is baked into the DSH
// process at launch: provider protocol, the ordered provider set (binding /
// group order / enabled membership), each provider's endpoint+model, and the
// resolved API keys (a rotation must reach the child too). The permission mode
// is included so a sandbox-preset change is detected even without a cached key.
func (s *WorkspaceSession) dshBackendSignature(ctx context.Context, mode string) (string, error) {
	if s.dshSignatureFn != nil {
		return s.dshSignatureFn(ctx)
	}
	if s.q == nil {
		return "", errors.New("dsh: workspace store unavailable")
	}
	snap, ok := sceneenv.ResolveDSHProviders(ctx, s.q, s.workspaceID)
	if !ok {
		return "", errDSHNoProvider
	}
	settings := s.dshSettings(ctx)
	type fingerprint struct {
		Protocol  string                 `json:"protocol"`
		Mode      string                 `json:"mode"`
		Settings  dshbackend.Settings    `json:"settings"`
		Fallback  []string               `json:"fallback"`
		Providers []sceneenv.DSHProvider `json:"providers"`
		Keys      []string               `json:"keys"`
	}
	keyIDs := make([]int64, 0, len(snap.Keys))
	for id := range snap.Keys {
		keyIDs = append(keyIDs, id)
	}
	sort.Slice(keyIDs, func(i, j int) bool { return keyIDs[i] < keyIDs[j] })
	keys := make([]string, 0, len(keyIDs))
	for _, id := range keyIDs {
		keys = append(keys, strconv.FormatInt(id, 10)+"="+snap.Keys[id])
	}
	raw, err := json.Marshal(fingerprint{
		Protocol:  snap.Protocol,
		Mode:      dshbackend.PermissionProfileKey(mode),
		Settings:  settings,
		Fallback:  snap.Fallback,
		Providers: snap.Providers,
		Keys:      keys,
	})
	if err != nil {
		return "", fmt.Errorf("dsh: fingerprint provider snapshot: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// dshBaseDir is the owner-scoped data directory HomeOptions.GenerateHome
// creates `<BaseDir>/dsh/<workspaceID>/` under. Mirrors service.OwnerRef.Root;
// agentproxy cannot import service (import cycle), and this path is ABI-stable.
func (s *WorkspaceSession) dshBaseDir() (string, error) {
	dataDir := ""
	if s.cfg != nil {
		dataDir = s.cfg.DataDir
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("dsh: data directory unavailable")
	}
	if s.ownerType != "user" && s.ownerType != "org" {
		return "", fmt.Errorf("dsh: invalid owner type %q", s.ownerType)
	}
	if s.ownerID <= 0 {
		return "", fmt.Errorf("dsh: workspace %d has no owner id", s.workspaceID)
	}
	dir := "users"
	if s.ownerType == "org" {
		dir = "orgs"
	}
	return filepath.Join(dataDir, dir, strconv.FormatInt(s.ownerID, 10)), nil
}

// dshCommand resolves the configured DSH binary.
func (s *WorkspaceSession) dshCommand() string {
	if s.cfg != nil {
		if cmd := strings.TrimSpace(s.cfg.Agent.DshCli.Command); cmd != "" {
			return cmd
		}
	}
	return dshbackend.DefaultCommand
}

// dshConfigArgs returns the configured DSH args. The default config value is
// ["--profile", "acp"], which dshProfileAndArgs folds into the Profile field so
// the child is not launched with a duplicated `--profile` flag.
func (s *WorkspaceSession) dshConfigArgs() []string {
	if s.cfg == nil {
		return nil
	}
	return append([]string(nil), s.cfg.Agent.DshCli.Args...)
}

// dshProfileAndArgs splits a configured arg list into the profile value and the
// remaining extra args. Both `--profile acp` and `--profile=acp` are accepted.
func dshProfileAndArgs(args []string) (profile string, extra []string) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--profile":
			if i+1 < len(args) {
				profile = args[i+1]
				i++
			}
		case strings.HasPrefix(args[i], "--profile="):
			profile = strings.TrimPrefix(args[i], "--profile=")
		default:
			extra = append(extra, args[i])
		}
	}
	return profile, extra
}

// addDSHMcpServers hands DSH its MCP client set at session/new: niuniu-mcp
// (boards / data / memory / documents) plus any scene-projected / hand-edited
// servers from .mcp.json. It also applies the MCP startup-failure policy
// (interactive degrades, autohost fails) and the one-time scene prompt prefix.
// Best-effort: a missing niuniu-mcp binary leaves DSH running without niuniu's
// tools, and the scene half is still attempted.
func (s *WorkspaceSession) addDSHMcpServers(ctx context.Context, workDir string, opts *dshbackend.Options) {
	servers, failOnStartup, promptPrefix := s.dshRuntimeMcp(ctx, workDir)
	opts.McpServers = servers
	opts.FailOnMcpStartup = failOnStartup
	opts.PromptPrefix = promptPrefix
}

// turnMsgID reads the current turn's correlation id (guarded by s.mu).
func (s *WorkspaceSession) turnMsgID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnMsgId
}
