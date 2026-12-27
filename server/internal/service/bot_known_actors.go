package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotKnownActorSourceChatRequest  = "chat_request"
	BotKnownActorSourceObserve      = "observe"
	BotKnownActorSourceAuditDenied  = "audit_denied"
	BotKnownActorSourceAuditAllowed = "audit_allowed"
)

// BotKnownActor is one deduplicated IM sender observed for a Bot binding or
// channel/chat scope, aggregated from pairing requests, observe records and
// inbound audit events (including denied ones).
type BotKnownActor struct {
	ActorExtID string     `json:"actor_ext_id"`
	ActorName  string     `json:"actor_name,omitempty"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	Sources    []string   `json:"sources"`
	IsOwner    bool       `json:"is_owner"`
	Allowed    bool       `json:"allowed"`
}

// BotKnownActorFilter selects the scope for known-actor aggregation. When
// BindingID is set the binding's channel/chat/thread are used and Allowed is
// evaluated against the binding allowlist; otherwise the explicit channel/chat
// scope is used and Allowed is always false.
type BotKnownActorFilter struct {
	ChannelID   int64
	ChatExtID   string
	ThreadExtID string
	BindingID   int64
}

type knownActorAcc struct {
	actorExtID string
	actorName  string
	nameAt     time.Time
	lastSeen   time.Time
	sources    map[string]bool
}

func (a *knownActorAcc) see(actor, name string, at time.Time, source string) {
	if a.sources == nil {
		a.sources = map[string]bool{}
	}
	a.sources[source] = true
	if at.After(a.lastSeen) {
		a.lastSeen = at
	}
	if strings.TrimSpace(name) != "" && (a.actorName == "" || at.After(a.nameAt)) {
		a.actorName = strings.TrimSpace(name)
		a.nameAt = at
	}
}

// ListBotKnownActors aggregates distinct IM senders for an owner-scoped Bot
// binding (or channel/chat scope) from bot_chat_requests, bot_observe_messages
// and bot_audit_events. Results are sorted by most recent activity first.
func (s *BotService) ListBotKnownActors(ctx context.Context, owner OwnerRef, botID int64, filter BotKnownActorFilter) ([]BotKnownActor, error) {
	if s.db == nil {
		return nil, errors.New("bot known actors: database unavailable")
	}
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	var binding *store.BotChatBinding
	if filter.BindingID > 0 {
		b, err := s.GetBotChatBinding(ctx, owner, botID, filter.BindingID)
		if err != nil {
			return nil, err
		}
		binding = &b
		filter.ChannelID = b.ChannelID
		filter.ChatExtID = b.ExternalChatID
		filter.ThreadExtID = b.ExternalThreadID
	}
	if filter.ChannelID <= 0 {
		return nil, ErrBotChatBindingChannelMissing
	}
	if _, err := s.validateChatBindingChannel(ctx, owner, filter.ChannelID); err != nil {
		return nil, err
	}
	channelOwnerRaw, _ := s.q.GetIMBotChannelOwnerActor(ctx, filter.ChannelID)

	accs := map[string]*knownActorAcc{}
	get := func(actor string) *knownActorAcc {
		acc, ok := accs[actor]
		if !ok {
			acc = &knownActorAcc{actorExtID: actor}
			accs[actor] = acc
		}
		return acc
	}

	if err := s.collectKnownActorsFromChatRequests(ctx, owner, filter, get); err != nil {
		return nil, err
	}
	if err := s.collectKnownActorsFromObserve(ctx, owner, botID, filter, get); err != nil {
		return nil, err
	}
	if err := s.collectKnownActorsFromAudit(ctx, owner, botID, filter, get); err != nil {
		return nil, err
	}

	allowedSet := map[string]bool{}
	if binding != nil {
		for _, entry := range DecodeBotChatBindingAllowlist(binding.Allowlist) {
			allowedSet[entry] = true
		}
	}
	bindingOwnerActor := ""
	if binding != nil {
		bindingOwnerActor = strings.TrimSpace(binding.OwnerActorID)
	}

	out := make([]BotKnownActor, 0, len(accs))
	for _, acc := range accs {
		isOwner := IMOwnerActorMatch(channelOwnerRaw, acc.actorExtID) ||
			(bindingOwnerActor != "" && bindingOwnerActor == acc.actorExtID)
		var lastSeen *time.Time
		if !acc.lastSeen.IsZero() {
			t := acc.lastSeen
			lastSeen = &t
		}
		out = append(out, BotKnownActor{
			ActorExtID: acc.actorExtID,
			ActorName:  acc.actorName,
			LastSeenAt: lastSeen,
			Sources:    orderedKnownActorSources(acc.sources),
			IsOwner:    isOwner,
			Allowed:    allowedSet[acc.actorExtID],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		ti, tj := out[i].LastSeenAt, out[j].LastSeenAt
		switch {
		case ti == nil && tj == nil:
			return out[i].ActorExtID < out[j].ActorExtID
		case ti == nil:
			return false
		case tj == nil:
			return true
		case !ti.Equal(*tj):
			return ti.After(*tj)
		default:
			return out[i].ActorExtID < out[j].ActorExtID
		}
	})
	return out, nil
}

func orderedKnownActorSources(set map[string]bool) []string {
	order := []string{
		BotKnownActorSourceChatRequest,
		BotKnownActorSourceObserve,
		BotKnownActorSourceAuditDenied,
		BotKnownActorSourceAuditAllowed,
	}
	out := make([]string, 0, len(set))
	for _, key := range order {
		if set[key] {
			out = append(out, key)
		}
	}
	return out
}

func (s *BotService) collectKnownActorsFromChatRequests(ctx context.Context, owner OwnerRef, filter BotKnownActorFilter, get func(string) *knownActorAcc) error {
	query := `SELECT actor_ext_id, chat_name, created_at, updated_at, decided_at
		FROM bot_chat_requests
		WHERE owner_type = ? AND owner_id = ? AND channel_id = ? AND actor_ext_id <> ''`
	args := []any{owner.Type, owner.ID, filter.ChannelID}
	if filter.ChatExtID != "" {
		query += ` AND external_chat_id = ?`
		args = append(args, filter.ChatExtID)
	}
	if filter.ThreadExtID != "" {
		query += ` AND external_thread_id = ?`
		args = append(args, filter.ThreadExtID)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var actor, chatName string
		var createdAt, updatedAt, decidedAt any
		if err := rows.Scan(&actor, &chatName, &createdAt, &updatedAt, &decidedAt); err != nil {
			return err
		}
		actor = strings.TrimSpace(actor)
		if actor == "" {
			continue
		}
		seen := latestKnownActorTime(parseObserveTime(createdAt), parseObserveTime(updatedAt), parseObserveTime(decidedAt))
		get(actor).see(actor, "", seen, BotKnownActorSourceChatRequest)
	}
	return rows.Err()
}

func (s *BotService) collectKnownActorsFromObserve(ctx context.Context, owner OwnerRef, botID int64, filter BotKnownActorFilter, get func(string) *knownActorAcc) error {
	query := `SELECT actor_ext_id, actor_name, observed_at, created_at
		FROM bot_observe_messages
		WHERE bot_id = ? AND owner_type = ? AND owner_id = ? AND channel_id = ? AND actor_ext_id <> ''`
	args := []any{botID, owner.Type, owner.ID, filter.ChannelID}
	if filter.ChatExtID != "" {
		query += ` AND external_chat_id = ?`
		args = append(args, filter.ChatExtID)
	}
	if filter.ThreadExtID != "" {
		query += ` AND external_thread_id = ?`
		args = append(args, filter.ThreadExtID)
	}
	query += ` ORDER BY id DESC LIMIT 2000`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var actor, name string
		var observedAt, createdAt any
		if err := rows.Scan(&actor, &name, &observedAt, &createdAt); err != nil {
			return err
		}
		actor = strings.TrimSpace(actor)
		if actor == "" {
			continue
		}
		seen := parseObserveTime(observedAt)
		if seen.IsZero() {
			seen = parseObserveTime(createdAt)
		}
		get(actor).see(actor, name, seen, BotKnownActorSourceObserve)
	}
	return rows.Err()
}

type knownActorAuditDetails struct {
	ActorExtID string `json:"actor_ext_id"`
	ActorName  string `json:"actor_name"`
	BindingID  int64  `json:"binding_id"`
	ChatExtID  string `json:"chat_ext_id"`
	ChannelID  int64  `json:"channel_id"`
}

func (s *BotService) collectKnownActorsFromAudit(ctx context.Context, owner OwnerRef, botID int64, filter BotKnownActorFilter, get func(string) *knownActorAcc) error {
	scopeBindings, err := s.q.ListBotChatBindingsByBotForOwner(ctx, store.ListBotChatBindingsByBotForOwnerParams{
		BotID: botID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if err != nil {
		return err
	}
	scopeBindingIDs := map[int64]bool{}
	for _, b := range scopeBindings {
		if b.ChannelID != filter.ChannelID {
			continue
		}
		if filter.ChatExtID != "" && b.ExternalChatID != "" && b.ExternalChatID != filter.ChatExtID {
			continue
		}
		if filter.ThreadExtID != "" && b.ExternalThreadID != "" && b.ExternalThreadID != filter.ThreadExtID {
			continue
		}
		scopeBindingIDs[b.ID] = true
	}
	if filter.BindingID > 0 {
		scopeBindingIDs = map[int64]bool{filter.BindingID: true}
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT outcome, details, source_ref, created_at
		 FROM bot_audit_events
		 WHERE bot_id = ? AND owner_type = ? AND owner_id = ?
		   AND event_type IN (?, ?)
		   AND details LIKE '%actor_ext_id%'
		 ORDER BY id DESC LIMIT 2000`,
		botID, owner.Type, owner.ID, BotAuditEventChatBindingInbound, BotAuditEventApprovalCallback)
	if err != nil {
		return err
	}
	defer rows.Close()
	sourceRefPrefix := fmt.Sprintf("im:%d:", filter.ChannelID)
	for rows.Next() {
		var outcome, detailsRaw, sourceRef string
		var createdAt any
		if err := rows.Scan(&outcome, &detailsRaw, &sourceRef, &createdAt); err != nil {
			return err
		}
		var d knownActorAuditDetails
		if json.Unmarshal([]byte(detailsRaw), &d) != nil {
			continue
		}
		actor := strings.TrimSpace(d.ActorExtID)
		if actor == "" {
			continue
		}
		if d.ChannelID > 0 && d.ChannelID != filter.ChannelID {
			continue
		}
		if d.BindingID > 0 {
			if !scopeBindingIDs[d.BindingID] {
				continue
			}
		} else {
			if !strings.HasPrefix(sourceRef, sourceRefPrefix) {
				continue
			}
			if filter.ChatExtID != "" && strings.TrimSpace(d.ChatExtID) != filter.ChatExtID {
				continue
			}
		}
		source := BotKnownActorSourceAuditAllowed
		if outcome == BotAuditOutcomeDenied {
			source = BotKnownActorSourceAuditDenied
		}
		get(actor).see(actor, d.ActorName, parseObserveTime(createdAt), source)
	}
	return rows.Err()
}

func latestKnownActorTime(times ...time.Time) time.Time {
	var latest time.Time
	for _, t := range times {
		if t.After(latest) {
			latest = t
		}
	}
	return latest
}
