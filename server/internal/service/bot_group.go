package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotGroupStatusActive   = "active"
	BotGroupStatusArchived = "archived"

	BotGroupMemberRoleMember    = "member"
	BotGroupMemberRoleModerator = "moderator"

	BotGroupSenderTypeBot    = "bot"
	BotGroupSenderTypeUser   = "user"
	BotGroupSenderTypeSystem = "system"

	BotGroupMessageKindMessage  = "message"
	BotGroupMessageKindDelegate = "delegate"

	MaxBotGroupMembers = 64

	maxBotGroupNameLen             = 100
	maxBotGroupDescriptionLen      = 1000
	maxBotGroupMessageBytes        = 32 * 1024
	maxBotGroupMetadataBytes       = 16 * 1024
	maxBotGroupIdempotencyKeyLen   = 128
	defaultBotGroupMessagePageSize = 50
	maxBotGroupMessagePageSize     = 200
)

var (
	ErrBotGroupNotFound             = errors.New("bot group not found")
	ErrBotGroupNameRequired         = errors.New("bot group name is required")
	ErrBotGroupNameInvalid          = errors.New("bot group name is invalid")
	ErrBotGroupDescriptionInvalid   = errors.New("bot group description is invalid")
	ErrBotGroupNameConflict         = errors.New("bot group name already exists for this owner")
	ErrBotGroupInvalidStatus        = errors.New("invalid bot group status")
	ErrBotGroupInvalidSettings      = errors.New("invalid bot group settings")
	ErrBotGroupSensitiveSettings    = errors.New("bot group settings must not contain secrets")
	ErrBotGroupMemberExists         = errors.New("bot is already a member of this group")
	ErrBotGroupMemberNotFound       = errors.New("bot group member not found")
	ErrBotGroupMemberLimit          = errors.New("bot group member limit reached")
	ErrBotGroupInvalidRole          = errors.New("invalid bot group member role")
	ErrBotGroupOwnerMismatch        = errors.New("bot group member must belong to the same owner")
	ErrBotGroupBotNotFound          = errors.New("bot not found")
	ErrBotGroupBotArchived          = errors.New("bot is archived and cannot be used in a group")
	ErrBotGroupMessageEmpty         = errors.New("message content is required")
	ErrBotGroupMessageTooLong       = errors.New("message content is too long")
	ErrBotGroupMessageInvalidSender = errors.New("invalid message sender")
	ErrBotGroupMessageInvalidKind   = errors.New("invalid message kind")
	ErrBotGroupMessageInvalidTarget = errors.New("invalid message target")
	ErrBotGroupMessageSelfTarget    = errors.New("message cannot target the sending bot itself")
	ErrBotGroupSenderNotMember      = errors.New("sender bot is not an active member of this group")
	ErrBotGroupTargetNotMember      = errors.New("target bot is not an active member of this group")
	ErrBotGroupMessageNotFound      = errors.New("message not found")
	ErrBotGroupInvalidMetadata      = errors.New("invalid message metadata")
	ErrBotGroupSensitiveMetadata    = errors.New("message metadata must not contain secrets")
	ErrBotGroupInvalidIdempotency   = errors.New("invalid idempotency key")
)

// BotGroupService owns owner-scoped Bot discussion groups, their membership
// and the persisted group message history (W1 Bot<->Bot collaboration).
type BotGroupService struct {
	q     *store.Queries
	db    *store.DB
	authz *Authz

	bots      *BotService
	deliverer MessageDeliverer

	commMu   sync.Mutex
	commHits map[string][]time.Time
	commLast map[string]time.Time
	commNow  func() time.Time
}

func NewBotGroupService(q *store.Queries, db *sql.DB, authz *Authz) *BotGroupService {
	return &BotGroupService{
		q: q, db: store.Wrap(db), authz: authz,
		commHits: map[string][]time.Time{},
		commLast: map[string]time.Time{},
		commNow:  time.Now,
	}
}

// SetBotService wires the Bot service used to resolve workspace -> Bot/Owner
// and to provision a target Bot's main workspace for group message delivery.
func (s *BotGroupService) SetBotService(b *BotService) { s.bots = b }

// SetMessageDeliverer wires the agent delivery path used to wake a target
// Bot's main conversation when a group message names it explicitly.
func (s *BotGroupService) SetMessageDeliverer(d MessageDeliverer) { s.deliverer = d }

// SetCommNowFunc overrides the clock used for group rate limiting/cooldowns.
// Exposed for deterministic tests; nil restores time.Now.
func (s *BotGroupService) SetCommNowFunc(fn func() time.Time) {
	if fn == nil {
		s.commNow = time.Now
		return
	}
	s.commNow = fn
}

func IsValidBotGroupStatus(s string) bool {
	return s == BotGroupStatusActive || s == BotGroupStatusArchived
}

func IsValidBotGroupRole(s string) bool {
	return s == BotGroupMemberRoleMember || s == BotGroupMemberRoleModerator
}

func (s *BotGroupService) getGroupForOwner(ctx context.Context, q *store.Queries, owner OwnerRef, id int64) (store.BotGroup, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotGroup{}, err
	}
	g, err := q.GetBotGroupForOwner(ctx, store.GetBotGroupForOwnerParams{
		ID:        id,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotGroup{}, ErrBotGroupNotFound
	}
	return g, err
}

// BotGroupListFilter filters owner-scoped group listings.
type BotGroupListFilter struct {
	Status string
}

func (s *BotGroupService) ListBotGroups(ctx context.Context, owner OwnerRef, filter BotGroupListFilter) ([]store.BotGroup, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if filter.Status == "" || filter.Status == "all" {
		return s.q.ListBotGroupsByOwner(ctx, store.ListBotGroupsByOwnerParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
	}
	if !IsValidBotGroupStatus(filter.Status) {
		return nil, ErrBotGroupInvalidStatus
	}
	return s.q.ListBotGroupsByOwnerAndStatus(ctx, store.ListBotGroupsByOwnerAndStatusParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		Status:    filter.Status,
	})
}

// BotGroupWithMemberCount is a group plus the number of members it has.
type BotGroupWithMemberCount struct {
	Group       store.BotGroup
	MemberCount int64
}

// ListBotGroupsForBot lists the groups the Bot is an enabled member of,
// scoped to the Bot's owner. A Bot outside the owner (or missing) is reported
// as ErrBotGroupBotNotFound, matching GET /api/bots/:id semantics.
func (s *BotGroupService) ListBotGroupsForBot(ctx context.Context, owner OwnerRef, botID int64) ([]BotGroupWithMemberCount, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if botID <= 0 {
		return nil, ErrBotGroupBotNotFound
	}
	if _, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrBotGroupBotNotFound
		}
		return nil, err
	}
	rows, err := s.q.ListBotGroupsForBot(ctx, store.ListBotGroupsForBotParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]BotGroupWithMemberCount, 0, len(rows))
	for _, r := range rows {
		out = append(out, BotGroupWithMemberCount{
			Group: store.BotGroup{
				ID:          r.ID,
				OwnerType:   r.OwnerType,
				OwnerID:     r.OwnerID,
				Name:        r.Name,
				Description: r.Description,
				CreatedBy:   r.CreatedBy,
				Status:      r.Status,
				Settings:    r.Settings,
				CreatedAt:   r.CreatedAt,
				UpdatedAt:   r.UpdatedAt,
			},
			MemberCount: r.MemberCount,
		})
	}
	return out, nil
}

// ListAccessibleBotGroups lists groups for the caller's personal space plus
// every organization they belong to. Mirrors BotService.ListAccessibleBots.
func (s *BotGroupService) ListAccessibleBotGroups(ctx context.Context, userID int64, filter BotGroupListFilter) ([]store.BotGroup, error) {
	if userID <= 0 {
		return s.ListBotGroups(ctx, OwnerRef{Type: "user", ID: 0}, filter)
	}
	orgIDs, err := s.q.ListOrgIDsForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]store.BotGroup, 0)
	personal, err := s.ListBotGroups(ctx, OwnerRef{Type: "user", ID: userID}, filter)
	if err != nil {
		return nil, err
	}
	out = append(out, personal...)
	for _, orgID := range orgIDs {
		groups, err := s.ListBotGroups(ctx, OwnerRef{Type: "org", ID: orgID}, filter)
		if err != nil {
			return nil, err
		}
		out = append(out, groups...)
	}
	return out, nil
}

func (s *BotGroupService) GetBotGroup(ctx context.Context, owner OwnerRef, id int64) (store.BotGroup, error) {
	return s.getGroupForOwner(ctx, s.q, owner, id)
}

func (s *BotGroupService) CountBotGroupMembers(ctx context.Context, owner OwnerRef, groupID int64) (int64, error) {
	if _, err := s.getGroupForOwner(ctx, s.q, owner, groupID); err != nil {
		return 0, err
	}
	return s.q.CountBotGroupMembers(ctx, groupID)
}

type CreateBotGroupInput struct {
	Owner       OwnerRef
	Name        string
	Description string
	Status      string
	Settings    string
	CreatedBy   *int64
}

func validateBotGroupName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", ErrBotGroupNameRequired
	}
	if utf8.RuneCountInString(name) > maxBotGroupNameLen {
		return "", ErrBotGroupNameInvalid
	}
	return name, nil
}

func validateBotGroupDescription(raw string) (string, error) {
	desc := strings.TrimSpace(raw)
	if utf8.RuneCountInString(desc) > maxBotGroupDescriptionLen {
		return "", ErrBotGroupDescriptionInvalid
	}
	return desc, nil
}

func normalizeBotGroupSettings(raw string) (string, error) {
	normalized, err := NormalizeBotSettings(raw)
	if errors.Is(err, ErrBotSensitiveSetting) {
		return "", ErrBotGroupSensitiveSettings
	}
	if err != nil {
		return "", ErrBotGroupInvalidSettings
	}
	return normalized, nil
}

func normalizeBotGroupMetadata(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if len(raw) > maxBotGroupMetadataBytes {
		return "", ErrBotGroupInvalidMetadata
	}
	normalized, err := NormalizeBotSettings(raw)
	if errors.Is(err, ErrBotSensitiveSetting) {
		return "", ErrBotGroupSensitiveMetadata
	}
	if err != nil {
		return "", ErrBotGroupInvalidMetadata
	}
	return normalized, nil
}

func (s *BotGroupService) CreateBotGroup(ctx context.Context, in CreateBotGroupInput) (store.BotGroup, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return store.BotGroup{}, err
	}
	name, err := validateBotGroupName(in.Name)
	if err != nil {
		return store.BotGroup{}, err
	}
	description, err := validateBotGroupDescription(in.Description)
	if err != nil {
		return store.BotGroup{}, err
	}
	status := in.Status
	if status == "" {
		status = BotGroupStatusActive
	}
	if !IsValidBotGroupStatus(status) {
		return store.BotGroup{}, ErrBotGroupInvalidStatus
	}
	settings, err := normalizeBotGroupSettings(in.Settings)
	if err != nil {
		return store.BotGroup{}, err
	}
	if _, err := s.q.GetBotGroupByNameForOwner(ctx, store.GetBotGroupByNameForOwnerParams{
		OwnerType: in.Owner.Type,
		OwnerID:   in.Owner.ID,
		Name:      name,
	}); err == nil {
		return store.BotGroup{}, ErrBotGroupNameConflict
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.BotGroup{}, err
	}
	var createdBy sql.NullInt64
	if in.CreatedBy != nil && *in.CreatedBy > 0 {
		createdBy = sql.NullInt64{Int64: *in.CreatedBy, Valid: true}
	}
	group, err := s.q.CreateBotGroup(ctx, store.CreateBotGroupParams{
		OwnerType:   in.Owner.Type,
		OwnerID:     in.Owner.ID,
		Name:        name,
		Description: description,
		CreatedBy:   createdBy,
		Status:      status,
		Settings:    settings,
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return store.BotGroup{}, ErrBotGroupNameConflict
		}
		return store.BotGroup{}, err
	}
	_ = s.appendAudit(ctx, s.q, in.Owner, group.ID, "owner", in.CreatedBy, nil, nil,
		"bot_group.created", "allowed", "", map[string]any{
			"name":   group.Name,
			"status": group.Status,
		})
	return group, nil
}

type UpdateBotGroupInput struct {
	Name        *string
	Description *string
	Status      *string
	Settings    *string
	ActorUserID *int64
}

func (s *BotGroupService) UpdateBotGroup(ctx context.Context, owner OwnerRef, id int64, in UpdateBotGroupInput) (store.BotGroup, error) {
	group, err := s.getGroupForOwner(ctx, s.q, owner, id)
	if err != nil {
		return store.BotGroup{}, err
	}
	changed := make([]string, 0, 4)
	if in.Name != nil {
		name, err := validateBotGroupName(*in.Name)
		if err != nil {
			return store.BotGroup{}, err
		}
		if name != group.Name {
			existing, err := s.q.GetBotGroupByNameForOwner(ctx, store.GetBotGroupByNameForOwnerParams{
				OwnerType: owner.Type,
				OwnerID:   owner.ID,
				Name:      name,
			})
			if err == nil && existing.ID != group.ID {
				return store.BotGroup{}, ErrBotGroupNameConflict
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return store.BotGroup{}, err
			}
			group.Name = name
			changed = append(changed, "name")
		}
	}
	if in.Description != nil {
		desc, err := validateBotGroupDescription(*in.Description)
		if err != nil {
			return store.BotGroup{}, err
		}
		if desc != group.Description {
			group.Description = desc
			changed = append(changed, "description")
		}
	}
	if in.Status != nil {
		status := strings.TrimSpace(*in.Status)
		if !IsValidBotGroupStatus(status) {
			return store.BotGroup{}, ErrBotGroupInvalidStatus
		}
		if status != group.Status {
			group.Status = status
			changed = append(changed, "status")
		}
	}
	if in.Settings != nil {
		settings, err := normalizeBotGroupSettings(*in.Settings)
		if err != nil {
			return store.BotGroup{}, err
		}
		if settings != group.Settings {
			group.Settings = settings
			changed = append(changed, "settings")
		}
	}
	updated, err := s.q.UpdateBotGroup(ctx, store.UpdateBotGroupParams{
		Name:        group.Name,
		Description: group.Description,
		Status:      group.Status,
		Settings:    group.Settings,
		ID:          group.ID,
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return store.BotGroup{}, ErrBotGroupNameConflict
		}
		return store.BotGroup{}, err
	}
	_ = s.appendAudit(ctx, s.q, owner, updated.ID, "owner", in.ActorUserID, nil, nil,
		"bot_group.updated", "allowed", "", map[string]any{"fields": changed})
	return updated, nil
}

func (s *BotGroupService) DeleteBotGroup(ctx context.Context, owner OwnerRef, id int64, actorUserID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	group, err := s.getGroupForOwner(ctx, qtx, owner, id)
	if err != nil {
		return err
	}
	if err := qtx.DeleteBotGroupMessages(ctx, group.ID); err != nil {
		return err
	}
	if err := qtx.DeleteBotGroupMembers(ctx, group.ID); err != nil {
		return err
	}
	if err := qtx.DeleteBotGroup(ctx, group.ID); err != nil {
		return err
	}
	if err := s.appendAudit(ctx, qtx, owner, group.ID, "owner", actorUserID, nil, nil,
		"bot_group.deleted", "allowed", "", map[string]any{"name": group.Name}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *BotGroupService) ListBotGroupMembers(ctx context.Context, owner OwnerRef, groupID int64) ([]store.ListBotGroupMembersRow, error) {
	if _, err := s.getGroupForOwner(ctx, s.q, owner, groupID); err != nil {
		return nil, err
	}
	return s.q.ListBotGroupMembers(ctx, groupID)
}

type AddBotGroupMemberInput struct {
	BotID       int64
	Role        string
	ActorUserID *int64
}

func (s *BotGroupService) AddBotGroupMember(ctx context.Context, owner OwnerRef, groupID int64, in AddBotGroupMemberInput) (store.BotGroupMember, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotGroupMember{}, err
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = BotGroupMemberRoleMember
	}
	if !IsValidBotGroupRole(role) {
		return store.BotGroupMember{}, ErrBotGroupInvalidRole
	}
	if in.BotID <= 0 {
		return store.BotGroupMember{}, ErrBotGroupBotNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.BotGroupMember{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	group, err := s.getGroupForOwner(ctx, qtx, owner, groupID)
	if err != nil {
		return store.BotGroupMember{}, err
	}
	bot, err := qtx.GetBot(ctx, in.BotID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		_ = s.appendAudit(ctx, s.q, owner, group.ID, "owner", in.ActorUserID, nil,
			botGroupInt64Ptr(in.BotID), "bot_group.member_add_denied", "denied", "bot_not_found",
			map[string]any{"bot_id": in.BotID})
		return store.BotGroupMember{}, ErrBotGroupBotNotFound
	}
	if err != nil {
		return store.BotGroupMember{}, err
	}
	if bot.OwnerType != group.OwnerType || bot.OwnerID != group.OwnerID {
		_ = tx.Rollback()
		_ = s.appendAudit(ctx, s.q, owner, group.ID, "owner", in.ActorUserID, nil,
			botGroupInt64Ptr(bot.ID), "bot_group.member_add_denied", "denied", "owner_mismatch",
			map[string]any{"bot_id": bot.ID})
		return store.BotGroupMember{}, ErrBotGroupOwnerMismatch
	}
	if bot.Status == BotStatusArchived {
		_ = tx.Rollback()
		_ = s.appendAudit(ctx, s.q, owner, group.ID, "owner", in.ActorUserID, nil,
			botGroupInt64Ptr(bot.ID), "bot_group.member_add_denied", "denied", "bot_archived",
			map[string]any{"bot_id": bot.ID})
		return store.BotGroupMember{}, ErrBotGroupBotArchived
	}
	if _, err := qtx.GetBotGroupMemberByBot(ctx, store.GetBotGroupMemberByBotParams{
		GroupID: group.ID,
		BotID:   bot.ID,
	}); err == nil {
		return store.BotGroupMember{}, ErrBotGroupMemberExists
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.BotGroupMember{}, err
	}
	count, err := qtx.CountBotGroupMembers(ctx, group.ID)
	if err != nil {
		return store.BotGroupMember{}, err
	}
	if count >= MaxBotGroupMembers {
		return store.BotGroupMember{}, ErrBotGroupMemberLimit
	}
	member, err := qtx.AddBotGroupMember(ctx, store.AddBotGroupMemberParams{
		GroupID: group.ID,
		BotID:   bot.ID,
		Role:    role,
		Enabled: 1,
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			return store.BotGroupMember{}, ErrBotGroupMemberExists
		}
		return store.BotGroupMember{}, err
	}
	if err := s.appendAudit(ctx, qtx, owner, group.ID, "owner", in.ActorUserID, nil,
		botGroupInt64Ptr(bot.ID), "bot_group.member_added", "allowed", "",
		map[string]any{"bot_id": bot.ID, "role": role}); err != nil {
		return store.BotGroupMember{}, err
	}
	if err := tx.Commit(); err != nil {
		return store.BotGroupMember{}, err
	}
	return member, nil
}

func (s *BotGroupService) RemoveBotGroupMember(ctx context.Context, owner OwnerRef, groupID, botID int64, actorUserID *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	group, err := s.getGroupForOwner(ctx, qtx, owner, groupID)
	if err != nil {
		return err
	}
	member, err := qtx.GetBotGroupMemberByBot(ctx, store.GetBotGroupMemberByBotParams{
		GroupID: group.ID,
		BotID:   botID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBotGroupMemberNotFound
	}
	if err != nil {
		return err
	}
	if err := qtx.RemoveBotGroupMember(ctx, store.RemoveBotGroupMemberParams{
		GroupID: group.ID,
		BotID:   botID,
	}); err != nil {
		return err
	}
	if err := s.appendAudit(ctx, qtx, owner, group.ID, "owner", actorUserID, nil,
		botGroupInt64Ptr(botID), "bot_group.member_removed", "allowed", "",
		map[string]any{"bot_id": botID, "role": member.Role}); err != nil {
		return err
	}
	return tx.Commit()
}

// BotGroupMessageInput is the base write path for group messages. Broadcast
// messages leave ToBotID nil and only persist history; explicit targets are
// persisted here and woken/delivered by later collaboration tasks.
type BotGroupMessageInput struct {
	Owner           OwnerRef
	GroupID         int64
	SenderType      string
	SenderBotID     *int64
	SenderUserID    *int64
	ToBotID         *int64
	Kind            string
	ParentMessageID *int64
	Content         string
	Metadata        string
	IdempotencyKey  string
}

// PostBotGroupMessage persists one group message. The second return value is
// true when an existing row was returned because IdempotencyKey matched.
// Broadcast writes never trigger delivery or wakeup.
func (s *BotGroupService) PostBotGroupMessage(ctx context.Context, in BotGroupMessageInput) (store.BotGroupMessage, bool, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return store.BotGroupMessage{}, false, err
	}
	senderType := strings.TrimSpace(in.SenderType)
	if senderType == "" {
		senderType = BotGroupSenderTypeBot
	}
	switch senderType {
	case BotGroupSenderTypeBot, BotGroupSenderTypeUser, BotGroupSenderTypeSystem:
	default:
		return store.BotGroupMessage{}, false, ErrBotGroupMessageInvalidSender
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = BotGroupMessageKindMessage
	}
	if kind != BotGroupMessageKindMessage && kind != BotGroupMessageKindDelegate {
		return store.BotGroupMessage{}, false, ErrBotGroupMessageInvalidKind
	}
	if strings.TrimSpace(in.Content) == "" {
		return store.BotGroupMessage{}, false, ErrBotGroupMessageEmpty
	}
	if len(in.Content) > maxBotGroupMessageBytes {
		return store.BotGroupMessage{}, false, ErrBotGroupMessageTooLong
	}
	idem := strings.TrimSpace(in.IdempotencyKey)
	if len(idem) > maxBotGroupIdempotencyKeyLen {
		return store.BotGroupMessage{}, false, ErrBotGroupInvalidIdempotency
	}
	metadata, err := normalizeBotGroupMetadata(in.Metadata)
	if err != nil {
		return store.BotGroupMessage{}, false, err
	}
	group, err := s.getGroupForOwner(ctx, s.q, in.Owner, in.GroupID)
	if err != nil {
		return store.BotGroupMessage{}, false, err
	}
	if group.Status != BotGroupStatusActive {
		return store.BotGroupMessage{}, false, ErrBotGroupNotFound
	}
	if idem != "" {
		existing, err := s.q.GetBotGroupMessageByIdempotencyKey(ctx, store.GetBotGroupMessageByIdempotencyKeyParams{
			GroupID:        group.ID,
			IdempotencyKey: idem,
		})
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return store.BotGroupMessage{}, false, err
		}
	}

	var senderBot sql.NullInt64
	if senderType == BotGroupSenderTypeBot {
		if in.SenderBotID == nil || *in.SenderBotID <= 0 {
			return store.BotGroupMessage{}, false, ErrBotGroupMessageInvalidSender
		}
		member, err := s.q.GetBotGroupMemberByBot(ctx, store.GetBotGroupMemberByBotParams{
			GroupID: group.ID,
			BotID:   *in.SenderBotID,
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && member.Enabled != 1) {
			_ = s.appendAudit(ctx, s.q, in.Owner, group.ID, "bot", in.SenderUserID, in.SenderBotID,
				in.SenderBotID, "bot_group.message_denied", "denied", "sender_not_member",
				map[string]any{"kind": kind})
			return store.BotGroupMessage{}, false, ErrBotGroupSenderNotMember
		}
		if err != nil {
			return store.BotGroupMessage{}, false, err
		}
		bot, err := s.q.GetBot(ctx, *in.SenderBotID)
		if errors.Is(err, sql.ErrNoRows) {
			return store.BotGroupMessage{}, false, ErrBotGroupSenderNotMember
		}
		if err != nil {
			return store.BotGroupMessage{}, false, err
		}
		if bot.OwnerType != group.OwnerType || bot.OwnerID != group.OwnerID {
			_ = s.appendAudit(ctx, s.q, in.Owner, group.ID, "bot", in.SenderUserID, in.SenderBotID,
				in.SenderBotID, "bot_group.message_denied", "denied", "sender_owner_mismatch",
				map[string]any{"kind": kind})
			return store.BotGroupMessage{}, false, ErrBotGroupOwnerMismatch
		}
		if bot.Status == BotStatusArchived {
			return store.BotGroupMessage{}, false, ErrBotGroupBotArchived
		}
		senderBot = sql.NullInt64{Int64: bot.ID, Valid: true}
	}

	var senderUser sql.NullInt64
	if in.SenderUserID != nil && *in.SenderUserID > 0 {
		senderUser = sql.NullInt64{Int64: *in.SenderUserID, Valid: true}
	}

	var toBot sql.NullInt64
	if in.ToBotID != nil && *in.ToBotID > 0 {
		target := *in.ToBotID
		if senderType == BotGroupSenderTypeBot && senderBot.Valid && target == senderBot.Int64 {
			return store.BotGroupMessage{}, false, ErrBotGroupMessageSelfTarget
		}
		targetMember, err := s.q.GetBotGroupMemberByBot(ctx, store.GetBotGroupMemberByBotParams{
			GroupID: group.ID,
			BotID:   target,
		})
		if errors.Is(err, sql.ErrNoRows) || (err == nil && targetMember.Enabled != 1) {
			_ = s.appendAudit(ctx, s.q, in.Owner, group.ID, senderActorType(senderType), in.SenderUserID, botGroupNullableInt64Ptr(senderBot),
				botGroupInt64Ptr(target), "bot_group.message_denied", "denied", "target_not_member",
				map[string]any{"kind": kind})
			return store.BotGroupMessage{}, false, ErrBotGroupTargetNotMember
		}
		if err != nil {
			return store.BotGroupMessage{}, false, err
		}
		targetBot, err := s.q.GetBot(ctx, target)
		if errors.Is(err, sql.ErrNoRows) {
			return store.BotGroupMessage{}, false, ErrBotGroupBotNotFound
		}
		if err != nil {
			return store.BotGroupMessage{}, false, err
		}
		if targetBot.OwnerType != group.OwnerType || targetBot.OwnerID != group.OwnerID {
			return store.BotGroupMessage{}, false, ErrBotGroupOwnerMismatch
		}
		if targetBot.Status == BotStatusArchived {
			return store.BotGroupMessage{}, false, ErrBotGroupBotArchived
		}
		toBot = sql.NullInt64{Int64: targetBot.ID, Valid: true}
	}

	var parent sql.NullInt64
	if in.ParentMessageID != nil && *in.ParentMessageID > 0 {
		parentMsg, err := s.q.GetBotGroupMessage(ctx, *in.ParentMessageID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && parentMsg.GroupID != group.ID) {
			return store.BotGroupMessage{}, false, ErrBotGroupMessageNotFound
		}
		if err != nil {
			return store.BotGroupMessage{}, false, err
		}
		parent = sql.NullInt64{Int64: parentMsg.ID, Valid: true}
	}

	msg, err := s.q.CreateBotGroupMessage(ctx, store.CreateBotGroupMessageParams{
		GroupID:         group.ID,
		SenderType:      senderType,
		SenderBotID:     senderBot,
		SenderUserID:    senderUser,
		ToBotID:         toBot,
		Kind:            kind,
		ParentMessageID: parent,
		Content:         in.Content,
		Metadata:        metadata,
		IdempotencyKey:  idem,
	})
	if err != nil {
		if idem != "" && isUniqueConstraintError(err) {
			existing, gerr := s.q.GetBotGroupMessageByIdempotencyKey(ctx, store.GetBotGroupMessageByIdempotencyKeyParams{
				GroupID:        group.ID,
				IdempotencyKey: idem,
			})
			if gerr == nil {
				return existing, true, nil
			}
		}
		return store.BotGroupMessage{}, false, err
	}
	return msg, false, nil
}

type BotGroupMessageListFilter struct {
	Limit    int
	BeforeID int64
}

func (s *BotGroupService) ListBotGroupMessages(ctx context.Context, owner OwnerRef, groupID int64, filter BotGroupMessageListFilter) ([]store.ListBotGroupMessagesRow, error) {
	if _, err := s.getGroupForOwner(ctx, s.q, owner, groupID); err != nil {
		return nil, err
	}
	limit := int64(filter.Limit)
	if limit <= 0 {
		limit = defaultBotGroupMessagePageSize
	}
	if limit > maxBotGroupMessagePageSize {
		limit = maxBotGroupMessagePageSize
	}
	before := filter.BeforeID
	if before <= 0 {
		before = math.MaxInt64
	}
	return s.q.ListBotGroupMessages(ctx, store.ListBotGroupMessagesParams{
		GroupID: groupID,
		ID:      before,
		Limit:   limit,
	})
}

func (s *BotGroupService) ListBotGroupAuditEvents(ctx context.Context, owner OwnerRef, groupID int64, limit int) ([]store.BotGroupAuditEvent, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return s.q.ListBotGroupAuditEvents(ctx, store.ListBotGroupAuditEventsParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		GroupID:   groupID,
		Limit:     int64(limit),
	})
}

func (s *BotGroupService) appendAudit(
	ctx context.Context,
	q *store.Queries,
	owner OwnerRef,
	groupID int64,
	actorType string,
	actorUserID *int64,
	actorBotID *int64,
	botID *int64,
	eventType, outcome, reason string,
	details map[string]any,
) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		raw = []byte("{}")
	}
	var actorUser, actorBot, botNull sql.NullInt64
	if actorUserID != nil && *actorUserID > 0 {
		actorUser = sql.NullInt64{Int64: *actorUserID, Valid: true}
	}
	if actorBotID != nil && *actorBotID > 0 {
		actorBot = sql.NullInt64{Int64: *actorBotID, Valid: true}
	}
	if botID != nil && *botID > 0 {
		botNull = sql.NullInt64{Int64: *botID, Valid: true}
	}
	_, err = q.CreateBotGroupAuditEvent(ctx, store.CreateBotGroupAuditEventParams{
		OwnerType:   owner.Type,
		OwnerID:     owner.ID,
		GroupID:     groupID,
		ActorType:   actorType,
		ActorUserID: actorUser,
		ActorBotID:  actorBot,
		EventType:   eventType,
		Outcome:     outcome,
		BotID:       botNull,
		Reason:      reason,
		Details:     string(raw),
	})
	return err
}

func senderActorType(senderType string) string {
	if senderType == BotGroupSenderTypeBot {
		return "bot"
	}
	if senderType == BotGroupSenderTypeSystem {
		return "system"
	}
	return "owner"
}

func botGroupInt64Ptr(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}

func botGroupNullableInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid || v.Int64 <= 0 {
		return nil
	}
	out := v.Int64
	return &out
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "unique failed")
}
