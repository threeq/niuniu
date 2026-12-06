package agentproxy

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// DSH usage bridge (design §6.3 / §6.5 / §10).
//
// ACP only exposes context pressure (`usage_update.used/size`), never billable
// tokens, so niuniu-dsh-bridge reads DSH's LLM `usage` projection and appends:
//
//	<DSH_STATE>/usage.jsonl           one cumulative event per turn/provider/model
//	<DSH_STATE>/provider-events.jsonl one event per same-turn provider switch
//
// After `session/prompt` returns, the host reads both files, applies only the
// usage delta it has not recorded yet (so a re-read or a second model call in
// one turn never double-counts), attributes tokens to
// workspace_token_hourly / model_usage_hourly (agent_cli=dsh) /
// provider_token_hourly, and writes a provider cooldown for the failed side of
// a switch. A missing bridge is not an error: the turn still runs and its usage
// is recorded with estimated=1.

const (
	dshUsageFile          = "usage.jsonl"
	dshProviderEventsFile = "provider-events.jsonl"
	dshIngestStateFile    = "usage-state.json"
)

// DSHEvent is one line from either bridge JSONL file. Type is "usage" or
// "provider_switch"; the remaining fields are populated per type.
type DSHEvent struct {
	Type string `json:"type"`

	SessionID string `json:"sessionId,omitempty"`
	Turn      int    `json:"turn,omitempty"`

	// usage
	Provider         string `json:"provider,omitempty"`
	Model            string `json:"model,omitempty"`
	InputTokens      int    `json:"inputTokens,omitempty"`
	OutputTokens     int    `json:"outputTokens,omitempty"`
	CacheReadTokens  int    `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int    `json:"cacheWriteTokens,omitempty"`

	// provider_switch
	From         string `json:"from,omitempty"`
	To           string `json:"to,omitempty"`
	Reason       string `json:"reason,omitempty"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`

	At        string `json:"at,omitempty"`
	Estimated bool   `json:"estimated,omitempty"`
}

type dshTokenTotals struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
}

// dshIngestState is the durable "already accounted" cursor for one workspace.
// Usage keys carry the last cumulative totals the host applied; switch keys are
// a simple seen-set. It lives beside the bridge output so a server restart does
// not re-apply the same turn.
type dshIngestState struct {
	Usage    map[string]dshTokenTotals `json:"usage,omitempty"`
	Switches map[string]bool           `json:"switches,omitempty"`
}

// dshIngestMu serializes read-modify-write of usage-state.json. Ingest runs at
// most once per completed turn per workspace, but two workspaces under the same
// owner are independent dirs and tests may run in parallel.
var dshIngestMu sync.Mutex

// IngestUsage reads usage.jsonl and returns the token DELTAS not yet applied.
// turn > 0 limits the read to that turn (used by focused callers/tests); turn 0
// ingests every outstanding event, which is what a completed ACP prompt does.
//
// Bridge events are cumulative per (sessionId, turn, provider, model). A second
// call with the same file therefore returns nothing; a later model call in the
// same turn returns only the growth.
func IngestUsage(stateDir string, turn int) ([]DSHEvent, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, nil
	}
	events, err := readDSHEvents(filepath.Join(stateDir, dshUsageFile), "usage", turn)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}

	dshIngestMu.Lock()
	defer dshIngestMu.Unlock()

	state := loadDSHIngestState(stateDir)
	out := make([]DSHEvent, 0, len(events))
	for _, ev := range events {
		key := dshUsageKey(ev)
		prev := state.Usage[key]
		cur := dshTokenTotals{
			Input:      ev.InputTokens,
			Output:     ev.OutputTokens,
			CacheRead:  ev.CacheReadTokens,
			CacheWrite: ev.CacheWriteTokens,
		}
		delta := dshTokenTotals{
			Input:      dshDelta(cur.Input, prev.Input),
			Output:     dshDelta(cur.Output, prev.Output),
			CacheRead:  dshDelta(cur.CacheRead, prev.CacheRead),
			CacheWrite: dshDelta(cur.CacheWrite, prev.CacheWrite),
		}
		state.Usage[key] = cur
		if delta.Input == 0 && delta.Output == 0 && delta.CacheRead == 0 && delta.CacheWrite == 0 {
			continue
		}
		ev.InputTokens = delta.Input
		ev.OutputTokens = delta.Output
		ev.CacheReadTokens = delta.CacheRead
		ev.CacheWriteTokens = delta.CacheWrite
		out = append(out, ev)
	}
	if err := saveDSHIngestState(stateDir, state); err != nil {
		return nil, err
	}
	return out, nil
}

// IngestProviderEvents reads provider-events.jsonl and returns the switch
// events not yet applied. Switch events are deduped by their full identity, so
// re-reading the file is a no-op.
func IngestProviderEvents(stateDir string, turn int) ([]DSHEvent, error) {
	if strings.TrimSpace(stateDir) == "" {
		return nil, nil
	}
	events, err := readDSHEvents(filepath.Join(stateDir, dshProviderEventsFile), "provider_switch", turn)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}

	dshIngestMu.Lock()
	defer dshIngestMu.Unlock()

	state := loadDSHIngestState(stateDir)
	out := make([]DSHEvent, 0, len(events))
	for _, ev := range events {
		key := dshSwitchKey(ev)
		if state.Switches[key] {
			continue
		}
		state.Switches[key] = true
		out = append(out, ev)
	}
	if err := saveDSHIngestState(stateDir, state); err != nil {
		return nil, err
	}
	return out, nil
}

// ingestDSHTurn is the post-prompt hook: read both bridge outputs, apply them,
// and fall back to estimated usage when the bridge reported nothing (design
// §6.5 — a missing/older bridge must never block the turn).
func (s *WorkspaceSession) ingestDSHTurn(ctx context.Context) {
	stateDir := s.dshStateDir()
	if stateDir == "" {
		s.recordDSHEstimatedUsage(ctx)
		return
	}

	switches, err := IngestProviderEvents(stateDir, 0)
	if err != nil {
		slog.Warn("dsh: ingest provider events failed", "workspaceID", s.workspaceID, "error", err)
	}
	usage, uerr := IngestUsage(stateDir, 0)
	if uerr != nil {
		slog.Warn("dsh: ingest usage failed", "workspaceID", s.workspaceID, "error", uerr)
	}

	s.applyDSHEvents(ctx, switches, usage)
	if len(usage) == 0 {
		s.recordDSHEstimatedUsage(ctx)
	}
}

// applyDSHEvents attributes one turn's bridge events. Usage events are keyed by
// the provider that actually served the call; switch events mark the provider
// that failed as cooling down and follow the one now in service.
func (s *WorkspaceSession) applyDSHEvents(ctx context.Context, switches, usage []DSHEvent) {
	for _, ev := range switches {
		s.applyDSHProviderSwitch(ctx, ev)
	}
	for _, ev := range usage {
		s.applyDSHUsage(ctx, ev)
	}
}

func (s *WorkspaceSession) applyDSHUsage(ctx context.Context, ev DSHEvent) {
	if s.q == nil {
		return
	}
	at := ev.occurredAt()
	providerID := s.dshProviderIDFromName(ev.Provider)
	if providerID <= 0 {
		s.mu.Lock()
		providerID = s.activeProviderID
		s.mu.Unlock()
	}
	if providerID > 0 {
		s.mu.Lock()
		s.activeProviderID = providerID
		s.mu.Unlock()
	}
	if s.isTemporary {
		return
	}

	if err := s.q.UpsertWorkspaceTokenHourly(ctx, store.UpsertWorkspaceTokenHourlyParams{
		WorkspaceID:         s.workspaceID,
		BucketHour:          at.UTC().Truncate(time.Hour),
		InputTokens:         int64(ev.InputTokens),
		OutputTokens:        int64(ev.OutputTokens),
		CacheCreationTokens: int64(ev.CacheWriteTokens),
		CacheReadTokens:     int64(ev.CacheReadTokens),
	}); err != nil {
		slog.Warn("dsh: UpsertWorkspaceTokenHourly failed", "workspaceID", s.workspaceID, "error", err)
	}

	// Same hourly totals, keyed by the subscription platform that served this
	// event. A switch mid-turn can therefore attribute the failed provider's
	// consumed tokens and the successful provider's separately.
	recordProviderTokens(ctx, s.q, providerID, s.ownerType, s.ownerID, at,
		ev.InputTokens, ev.OutputTokens, ev.CacheWriteTokens, ev.CacheReadTokens)

	recordModelUsage(ctx, s.q, modelUsageParams{
		OwnerType:           s.ownerType,
		OwnerID:             s.ownerID,
		ProjectID:           s.projectID,
		WorkspaceID:         s.workspaceID,
		AgentCLI:            "dsh",
		ModelName:           ev.Model,
		ProviderID:          providerID,
		InputTokens:         ev.InputTokens,
		OutputTokens:        ev.OutputTokens,
		CacheCreationTokens: ev.CacheWriteTokens,
		CacheReadTokens:     ev.CacheReadTokens,
		InteractionCount:    1,
		Estimated:           ev.Estimated,
		At:                  at,
	})
}

func (s *WorkspaceSession) applyDSHProviderSwitch(ctx context.Context, ev DSHEvent) {
	if s.q == nil {
		return
	}
	fromID := s.dshProviderIDFromName(ev.From)
	if fromID <= 0 {
		return
	}
	at := ev.occurredAt()
	until := at.Add(dshCooldownFor(ev.Reason, ev.RetryAfterMs))
	if err := sceneenv.MarkProviderCooldown(ctx, s.q, fromID, until); err != nil {
		slog.Warn("dsh: mark provider cooldown failed",
			"workspaceID", s.workspaceID, "providerID", fromID, "error", err)
	}
	if toID := s.dshProviderIDFromName(ev.To); toID > 0 {
		s.mu.Lock()
		s.activeProviderID = toID
		s.mu.Unlock()
	}
	if s.hub != nil {
		s.hub.Broadcast(s.workspaceID, NewOutputEvent(
			EventSystemInfo,
			"已切换到备用 provider（"+ev.From+" → "+ev.To+"）",
			s.turnMsgID(), "system", s.workspaceID))
	}
}

// recordDSHEstimatedUsage records one request with estimated=1 when the bridge
// produced no usage line. The row is a floor, not a measurement (design §10.3).
func (s *WorkspaceSession) recordDSHEstimatedUsage(ctx context.Context) {
	if s.q == nil || s.isTemporary {
		return
	}
	s.mu.Lock()
	providerID := s.activeProviderID
	s.mu.Unlock()
	recordModelUsage(ctx, s.q, modelUsageParams{
		OwnerType:        s.ownerType,
		OwnerID:          s.ownerID,
		ProjectID:        s.projectID,
		WorkspaceID:      s.workspaceID,
		AgentCLI:         "dsh",
		ModelName:        s.resolveUsageModelName(ctx, providerID),
		ProviderID:       providerID,
		InteractionCount: 1,
		Estimated:        true,
		At:               time.Now(),
	})
}

// dshStateDir is the bridge output directory GenerateHome created:
// <owner root>/dsh/<workspaceID>/state.
func (s *WorkspaceSession) dshStateDir() string {
	base, err := s.dshBaseDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "dsh", strconv.FormatInt(s.workspaceID, 10), "state")
}

func readDSHEvents(path, wantType string, turn int) ([]DSHEvent, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(raw), "\n")
	events := make([]DSHEvent, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev DSHEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			// A bridge may be mid-append; a partial line is skipped, not fatal.
			continue
		}
		if ev.Type != wantType {
			continue
		}
		if turn > 0 && ev.Turn != turn {
			continue
		}
		events = append(events, ev)
	}
	return events, nil
}

func loadDSHIngestState(stateDir string) dshIngestState {
	state := dshIngestState{
		Usage:    make(map[string]dshTokenTotals),
		Switches: make(map[string]bool),
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, dshIngestStateFile))
	if err != nil {
		return state
	}
	var loaded dshIngestState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		slog.Warn("dsh: parse usage-state.json failed; starting fresh", "stateDir", stateDir, "error", err)
		return state
	}
	if loaded.Usage != nil {
		state.Usage = loaded.Usage
	}
	if loaded.Switches != nil {
		state.Switches = loaded.Switches
	}
	return state
}

func saveDSHIngestState(stateDir string, state dshIngestState) error {
	if len(state.Usage) > 4096 {
		// The bridge's own ledger is bounded to recent turns; beyond that the
		// host only needs to forget old totals rather than grow without bound.
		for key := range state.Usage {
			delete(state.Usage, key)
			if len(state.Usage) <= 2048 {
				break
			}
		}
	}
	if len(state.Switches) > 4096 {
		for key := range state.Switches {
			delete(state.Switches, key)
			if len(state.Switches) <= 2048 {
				break
			}
		}
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, dshIngestStateFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func dshUsageKey(ev DSHEvent) string {
	return strings.Join([]string{
		ev.SessionID, strconv.Itoa(ev.Turn), ev.Provider, ev.Model,
	}, "|")
}

func dshSwitchKey(ev DSHEvent) string {
	return strings.Join([]string{
		ev.SessionID, strconv.Itoa(ev.Turn), ev.From, ev.To, ev.Reason, ev.At,
	}, "|")
}

// dshDelta returns the growth from a cumulative series. A decrease means the
// bridge restarted its ledger (or the turn counter reset), so the new value is
// a fresh delta rather than a negative amount.
func dshDelta(cur, prev int) int {
	if cur >= prev {
		return cur - prev
	}
	return cur
}

// dshProviderIDFromName resolves a bridge provider name to the env provider id
// it belongs to. Route names are normally niuniu-p<id>; a native DeepSeek
// route (deepseek-official / deepseek-account) is resolved through the map the
// host recorded when it resolved the snapshot.
func (s *WorkspaceSession) dshProviderIDFromName(name string) int64 {
	name = strings.TrimSpace(name)
	s.mu.Lock()
	id := s.dshProviderIDs[name]
	s.mu.Unlock()
	if id > 0 {
		return id
	}
	const prefix = "niuniu-p"
	if !strings.HasPrefix(name, prefix) {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(name, prefix), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func dshCooldownFor(reason string, retryAfterMs int64) time.Duration {
	if retryAfterMs > 0 {
		return time.Duration(retryAfterMs) * time.Millisecond
	}
	switch strings.ToUpper(reason) {
	case "AUTH":
		return 10 * time.Minute
	case "QUOTA":
		return 30 * time.Minute
	case "RATE_LIMIT":
		return time.Minute
	default:
		return time.Minute
	}
}

// occurredAt parses the bridge timestamp; a missing/invalid one falls back to
// the current time so accounting still lands in a sensible bucket.
func (ev DSHEvent) occurredAt() time.Time {
	if ev.At != "" {
		if t, err := time.Parse(time.RFC3339Nano, ev.At); err == nil {
			return t
		}
	}
	return time.Now()
}
