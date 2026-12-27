package service

// Intake pipeline collaborators shared by IM-derived sources (email / GitHub /
// webhook). The legacy project-level IM source adapter and resolver/executor
// were removed together with the im_bot_chats tables (task #44); Bot-first IM
// uses the Bot chat bindings + observe pipeline instead.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/intake"
	"github.com/niuniu-dev/niuniu/internal/store"
)

var errRouteIncomplete = errors.New("imbot intake: router returned an incomplete target")

// triggerTime is the platform's send time, falling back to arrival time when
// the adapter could not determine it. Staleness compares against this, so a
// backlog delivered after a reconnect is judged by when it was sent.
func triggerTime(ev imbot.InboundEvent) time.Time {
	if !ev.SentAt.IsZero() {
		return ev.SentAt
	}
	return time.Now()
}


// --- Store ------------------------------------------------------------------

// imbotIntakeStore persists intake events and decisions through the shared
// sqlc queries.
type imbotIntakeStore struct{ q *store.Queries }

// RecordEvent is idempotent on (source_kind, source_ref, event_ext_id): the
// UNIQUE constraint plus INSERT OR IGNORE means a redelivered event inserts no
// row, which the pipeline reads as a duplicate.
//
// Phase 1 dual-write: the legacy im_bot_inbox row is written here too, so both
// tables carry the event. HandleInbound's early admission guard also writes it
// before this runs (an unknown or unpaired chat must not re-seed on redelivery),
// which makes this insert a no-op in the common path.
func (st imbotIntakeStore) RecordEvent(ctx context.Context, t intake.Trigger) (intake.EventRecord, error) {
	eventExtID := t.EventID
	if eventExtID == "" {
		// No platform id at all: never dedupe unrelated messages.
		eventExtID = fmt.Sprintf("%s#%d", t.EventKind, time.Now().UnixNano())
	}
	payload := "{}"
	if len(t.Raw) > 0 {
		payload = string(t.Raw)
	}
	params := store.CreateIntakeEventParams{
		ProjectID:   t.ProjectID,
		SourceKind:  t.SourceKind,
		SourceRef:   t.SourceRef,
		EventExtID:  eventExtID,
		EventKind:   t.EventKind,
		ActorExtID:  t.Actor.ExtID,
		ActorName:   t.Actor.Name,
		ThreadExtID: t.Thread.ThreadExtID,
		PayloadJson: payload,
	}
	row, err := st.q.CreateIntakeEvent(ctx, params)
	if errors.Is(err, sql.ErrNoRows) {
		existing, gerr := st.q.GetIntakeEventByKey(ctx, store.GetIntakeEventByKeyParams{
			SourceKind: t.SourceKind, SourceRef: t.SourceRef, EventExtID: eventExtID,
		})
		if gerr != nil {
			return intake.EventRecord{}, gerr
		}
		return intake.EventRecord{ID: existing.ID, Duplicate: true}, nil
	}
	if err != nil {
		return intake.EventRecord{}, err
	}
	st.recordLegacyInbox(ctx, t)
	return intake.EventRecord{ID: row.ID}, nil
}

// recordLegacyInbox mirrors a newly recorded intake event into im_bot_inbox.
// Only events with a real platform id are mirrored: the legacy table is keyed on
// that id, and a synthesized one would be meaningless there. Best-effort — the
// intake event is already stored, so losing the mirror only affects the Phase-2
// cutover, not this delivery.
func (st imbotIntakeStore) recordLegacyInbox(ctx context.Context, t intake.Trigger) {
	if t.EventID == "" {
		return
	}
	channelID, err := strconv.ParseInt(t.SourceRef, 10, 64)
	if err != nil || channelID == 0 {
		return
	}
	_ = st.q.CreateIMBotInboxEvent(ctx, store.CreateIMBotInboxEventParams{
		ChannelID: channelID, EventExtID: t.EventID,
	})
}

func (st imbotIntakeStore) RecordDecision(ctx context.Context, rec intake.DecisionRecord) (int64, error) {
	matched := "[]"
	if len(rec.MatchedRuleIDs) > 0 {
		b, err := json.Marshal(rec.MatchedRuleIDs)
		if err != nil {
			return 0, err
		}
		matched = string(b)
	}
	wouldDo := "{}"
	if rec.WouldDo != nil {
		b, err := json.Marshal(rec.WouldDo)
		if err != nil {
			return 0, err
		}
		wouldDo = string(b)
	}
	row, err := st.q.CreateIntakeDecision(ctx, store.CreateIntakeDecisionParams{
		EventID:            rec.EventID,
		ProjectID:          rec.ProjectID,
		ModeAtDecision:     string(rec.Mode),
		Strength:           string(rec.Strength),
		Decision:           string(rec.Decision),
		Executed:           0,
		ReasonCode:         rec.ReasonCode,
		ReasonText:         rec.ReasonText,
		MatchedRuleIdsJson: matched,
		PolicyVersion:      rec.PolicyVersion,
		IssueID:            validID(rec.Thread.IssueID),
		WorkspaceID:        validID(rec.Thread.WorkspaceID),
		ConversationExtID:  rec.ConversationExtID,
		WouldDoJson:        wouldDo,
	})
	if err != nil {
		return 0, err
	}
	return row.ID, nil
}

func (st imbotIntakeStore) MarkExecuted(ctx context.Context, decisionID int64, res intake.ExecutionResult) error {
	_, err := st.q.SetIntakeDecisionExecuted(ctx, store.SetIntakeDecisionExecutedParams{
		IssueID:     validID(res.IssueID),
		WorkspaceID: validID(res.WorkspaceID),
		ID:          decisionID,
	})
	return err
}

// ListPendingSuggestions returns the unconsumed dry-run suggestions raised in one
// conversation, decoding each one's proposed goal.
func (st imbotIntakeStore) ListPendingSuggestions(ctx context.Context, projectID int64, conversationExtID string) ([]intake.PendingSuggestion, error) {
	rows, err := st.q.ListPendingSuggestionsForConversation(ctx, store.ListPendingSuggestionsForConversationParams{
		ProjectID: projectID, ConversationExtID: conversationExtID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]intake.PendingSuggestion, 0, len(rows))
	for _, row := range rows {
		var wd struct {
			Brief *intake.TaskBrief `json:"brief"`
		}
		_ = json.Unmarshal([]byte(row.WouldDoJson), &wd)
		goal := ""
		if wd.Brief != nil {
			goal = wd.Brief.Goal
		}
		out = append(out, intake.PendingSuggestion{ID: row.ID, Goal: goal})
	}
	return out, nil
}

// MarkSuggestionsConsumed marks each suggestion handled. It is idempotent and
// skips rows another execution already consumed.
func (st imbotIntakeStore) MarkSuggestionsConsumed(ctx context.Context, ids []int64) error {
	for _, id := range ids {
		if err := st.q.MarkIntakeDecisionsConsumed(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (st imbotIntakeStore) ReserveDailySlot(ctx context.Context, projectID int64, sourceKind, day string, cap int64) (bool, error) {
	return st.q.ReserveIntakeDailySlot(ctx, store.ReserveIntakeDailySlotParams{
		ProjectID: projectID, SourceKind: sourceKind, Day: day, Cap: cap,
	})
}

func (st imbotIntakeStore) ReleaseDailySlot(ctx context.Context, projectID int64, sourceKind, day string) error {
	return st.q.ReleaseIntakeDailySlot(ctx, projectID, sourceKind, day)
}

func validID(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: id > 0}
}

// --- Policy -----------------------------------------------------------------

// imbotPolicy loads the effective policy for one project+source. A project with
// no stored settings yields ModeOff with empty lists — never a permissive
// default (the pipeline's contract).
type imbotPolicy struct{ q *store.Queries }

func (p imbotPolicy) LoadPolicy(ctx context.Context, projectID int64, sourceKind string) (intake.Policy, error) {
	pol := intake.Policy{ProjectID: projectID, SourceKind: sourceKind, Mode: intake.ModeOff}

	// The project-level stop switch is independent of per-source settings.
	state, err := p.q.GetIntakeProjectState(ctx, projectID)
	switch {
	case err == nil:
		pol.Paused = state.Paused != 0
	case errors.Is(err, sql.ErrNoRows):
		// No state row: not paused.
	default:
		return intake.Policy{}, err
	}

	row, err := p.q.GetIntakeSetting(ctx, store.GetIntakeSettingParams{
		ProjectID: projectID, SourceKind: sourceKind,
	})
	switch {
	case err == nil:
		// The project switch is authoritative: a disabled source is off for every
		// chat, whatever mode the chat itself carries.
		if row.Enabled == 0 {
			pol.Mode = intake.ModeOff
		} else {
			pol.Mode = intakeMode(row.Mode)
		}
		pol.DailyCap = row.DailyCap
		pol.AllowList = decodeStringList(row.AllowListJson)
		pol.BotList = decodeStringList(row.BotListJson)
	case errors.Is(err, sql.ErrNoRows):
		// No policy configured: explicit work only.
	default:
		return intake.Policy{}, err
	}

	rules, err := p.q.ListEnabledIntakeRules(ctx, store.ListEnabledIntakeRulesParams{
		ProjectID: projectID, SourceKind: sourceKind,
	})
	if err != nil {
		return intake.Policy{}, err
	}
	pol.Rules = make([]intake.Rule, 0, len(rules))
	for _, r := range rules {
		pol.Rules = append(pol.Rules, intake.Rule{
			ID:          r.ID,
			Name:        r.Name,
			Instruction: r.Instruction,
			Priority:    r.Priority,
			Enabled:     r.Enabled != 0,
			Conditions:  decodeRuleConditions(r.ConditionsJson),
		})
	}

	version, err := p.q.GetLatestIntakePolicyVersion(ctx, store.GetLatestIntakePolicyVersionParams{
		ProjectID: projectID, SourceKind: sourceKind,
	})
	switch {
	case err == nil:
		pol.Version = version.Version
	case errors.Is(err, sql.ErrNoRows):
		// No snapshot yet: version 0 means "no policy". The row is only written
		// when settings change, so an unconfigured project never has one.
	default:
		return intake.Policy{}, err
	}
	return pol, nil
}

// intakeMode maps a stored mode string onto the pipeline's enum. Unknown values
// degrade to off — the conservative choice that still lets explicit work run.
func intakeMode(mode string) intake.Mode {
	switch intake.Mode(strings.TrimSpace(mode)) {
	case intake.ModeObserve:
		return intake.ModeObserve
	case intake.ModeAuto:
		return intake.ModeAuto
	default:
		return intake.ModeOff
	}
}

// decodeRuleConditions parses a stored conditions JSON blob. A malformed rule
// keeps no conditions, which means it never matches (an empty rule is not a
// catch-all) — the safe direction.
func decodeRuleConditions(raw string) intake.RuleConditions {
	var cond intake.RuleConditions
	if strings.TrimSpace(raw) == "" {
		return cond
	}
	_ = json.Unmarshal([]byte(raw), &cond)
	return cond
}
