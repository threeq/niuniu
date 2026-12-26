package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

var (
	ErrBotChatRequestNotFound       = errors.New("bot chat request not found")
	ErrBotChatRequestInvalid        = errors.New("invalid bot chat request")
	ErrBotChatRequestStatusInvalid  = errors.New("invalid bot chat request status")
	ErrBotChatRequestAlreadyDecided = errors.New("bot chat request already decided")
)

type CreateBotChatRequestInput struct {
	ChannelID        int64
	ExternalChatID   string
	ExternalThreadID string
	ChatName         string
	ChatType         string
	ActorExtID       string
	SampleMessage    string
}

type ApproveBotChatRequestInput struct {
	BotID            int64
	Purpose          string
	TriggerMode      string
	ReplyPolicy      string
	DefaultProjectID *int64
	Allowlist        json.RawMessage
	ExternalChatName string
	ExternalChatType string
	OwnerActorID     string
}

func normalizeChatRequestChatType(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return BotChatBindingChatTypeGroup, nil
	}
	if !IsValidBotChatBindingChatType(v) {
		return "", ErrBotChatRequestInvalid
	}
	return v, nil
}

// RecordBotChatRequest creates or refreshes a pending pairing request for an
// unpaired chat/thread. Repeated inbound messages update the sample/name/actor
// and keep the request pending. An already-approved request is returned as-is.
func (s *BotService) RecordBotChatRequest(ctx context.Context, owner OwnerRef, in CreateBotChatRequestInput) (store.BotChatRequest, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotChatRequest{}, err
	}
	if _, err := s.validateChatBindingChannel(ctx, owner, in.ChannelID); err != nil {
		return store.BotChatRequest{}, err
	}
	chatID := strings.TrimSpace(in.ExternalChatID)
	threadID := strings.TrimSpace(in.ExternalThreadID)
	if chatID == "" {
		return store.BotChatRequest{}, ErrBotChatRequestInvalid
	}
	chatType, err := normalizeChatRequestChatType(in.ChatType)
	if err != nil {
		return store.BotChatRequest{}, err
	}
	existing, err := s.q.GetBotChatRequestByChat(ctx, store.GetBotChatRequestByChatParams{
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
	})
	if err == nil {
		if existing.OwnerType != owner.Type || existing.OwnerID != owner.ID {
			return store.BotChatRequest{}, ErrBotOwnerMismatch
		}
		if existing.Status == "approved" {
			return existing, nil
		}
		return s.q.UpdateBotChatRequestPending(ctx, store.UpdateBotChatRequestPendingParams{
			ChatName:      strings.TrimSpace(in.ChatName),
			ChatType:      chatType,
			ActorExtID:    strings.TrimSpace(in.ActorExtID),
			SampleMessage: strings.TrimSpace(in.SampleMessage),
			ID:            existing.ID,
		})
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return store.BotChatRequest{}, err
	}
	return s.q.CreateBotChatRequest(ctx, store.CreateBotChatRequestParams{
		OwnerType:        owner.Type,
		OwnerID:          owner.ID,
		ChannelID:        in.ChannelID,
		ExternalChatID:   chatID,
		ExternalThreadID: threadID,
		ChatName:         strings.TrimSpace(in.ChatName),
		ChatType:         chatType,
		ActorExtID:       strings.TrimSpace(in.ActorExtID),
		SampleMessage:    strings.TrimSpace(in.SampleMessage),
		Status:           "pending",
	})
}

func (s *BotService) GetBotChatRequest(ctx context.Context, owner OwnerRef, requestID int64) (store.BotChatRequest, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotChatRequest{}, err
	}
	row, err := s.q.GetBotChatRequestForOwner(ctx, store.GetBotChatRequestForOwnerParams{
		ID: requestID, OwnerType: owner.Type, OwnerID: owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotChatRequest{}, ErrBotChatRequestNotFound
	}
	return row, err
}

func (s *BotService) ListBotChatRequests(ctx context.Context, owner OwnerRef, status string) ([]store.BotChatRequest, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	status = strings.TrimSpace(status)
	if status == "" {
		return s.q.ListBotChatRequestsByOwner(ctx, store.ListBotChatRequestsByOwnerParams{
			OwnerType: owner.Type, OwnerID: owner.ID,
		})
	}
	switch status {
	case "pending", "approved", "rejected":
	default:
		return nil, ErrBotChatRequestStatusInvalid
	}
	return s.q.ListBotChatRequestsByOwnerAndStatus(ctx, store.ListBotChatRequestsByOwnerAndStatusParams{
		OwnerType: owner.Type, OwnerID: owner.ID, Status: status,
	})
}

// ApproveBotChatRequest approves a pending request by creating a Bot chat
// binding for the requested bot/channel/chat/thread, recording the request's
// actor as the binding's (and channel's) Owner IM identity, and marking the
// request approved. Cross-owner bots/channels are rejected.
func (s *BotService) ApproveBotChatRequest(ctx context.Context, owner OwnerRef, requestID int64, approverUserID int64, in ApproveBotChatRequestInput) (store.BotChatBinding, error) {
	req, err := s.GetBotChatRequest(ctx, owner, requestID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	if req.Status != "pending" {
		return store.BotChatBinding{}, ErrBotChatRequestAlreadyDecided
	}
	if in.BotID <= 0 {
		return store.BotChatBinding{}, ErrBotNotFound
	}
	ch, err := s.validateChatBindingChannel(ctx, owner, req.ChannelID)
	if err != nil {
		return store.BotChatBinding{}, err
	}
	purpose := strings.TrimSpace(in.Purpose)
	if purpose == "" {
		purpose = BotChatBindingPurposeTask
	}
	chatName := req.ChatName
	if strings.TrimSpace(in.ExternalChatName) != "" {
		chatName = strings.TrimSpace(in.ExternalChatName)
	}
	chatType := req.ChatType
	if strings.TrimSpace(in.ExternalChatType) != "" {
		chatType = strings.TrimSpace(in.ExternalChatType)
	}
	ownerActorID := strings.TrimSpace(in.OwnerActorID)
	if ownerActorID == "" {
		ownerActorID = strings.TrimSpace(req.ActorExtID)
	}
	enabled := true
	var pairedBy *int64
	if approverUserID > 0 {
		pairedBy = &approverUserID
	}
	binding, err := s.CreateBotChatBinding(ctx, owner, in.BotID, CreateBotChatBindingInput{
		ChannelID:        req.ChannelID,
		ExternalChatID:   req.ExternalChatID,
		ExternalThreadID: req.ExternalThreadID,
		Purpose:          purpose,
		TriggerMode:      in.TriggerMode,
		ReplyPolicy:      in.ReplyPolicy,
		DefaultProjectID: in.DefaultProjectID,
		Allowlist:        in.Allowlist,
		Enabled:          &enabled,
		Status:           BotChatBindingStatusActive,
		ExternalChatName: chatName,
		ExternalChatType: chatType,
		OwnerActorID:     ownerActorID,
		PairedBy:         pairedBy,
	})
	if err != nil {
		return store.BotChatBinding{}, err
	}
	// Stamp pairing metadata: owner actor id (recorded once), paired_by, paired_at.
	var pairedBySQL sql.NullInt64
	if approverUserID > 0 {
		pairedBySQL = sql.NullInt64{Int64: approverUserID, Valid: true}
	}
	if paired, perr := s.q.SetBotChatBindingPaired(ctx, store.SetBotChatBindingPairedParams{
		OwnerActorID: ownerActorID,
		PairedBy:     pairedBySQL,
		ID:           binding.ID,
		BotID:        binding.BotID,
	}); perr == nil {
		binding = paired
	}
	// Propagate the Owner's IM actor identity to the channel when unset.
	if actor := strings.TrimSpace(req.ActorExtID); actor != "" {
		_ = s.q.SetIMBotChannelOwnerActor(ctx, store.SetIMBotChannelOwnerActorParams{
			OwnerActorID: actor,
			ID:           ch.ID,
		})
	}
	var approvedBy sql.NullInt64
	if approverUserID > 0 {
		approvedBy = sql.NullInt64{Int64: approverUserID, Valid: true}
	}
	if _, err := s.q.ApproveBotChatRequest(ctx, store.ApproveBotChatRequestParams{
		ApprovedBotID:     sql.NullInt64{Int64: binding.BotID, Valid: true},
		ApprovedBindingID: sql.NullInt64{Int64: binding.ID, Valid: true},
		ApprovedBy:        approvedBy,
		ID:                req.ID,
	}); err != nil {
		// Roll back the just-created binding if the request was decided concurrently.
		_ = s.q.DeleteBotChatBinding(ctx, store.DeleteBotChatBindingParams{ID: binding.ID, BotID: binding.BotID})
		if errors.Is(err, sql.ErrNoRows) {
			return store.BotChatBinding{}, ErrBotChatRequestAlreadyDecided
		}
		return store.BotChatBinding{}, err
	}
	return binding, nil
}

// RejectBotChatRequest rejects a pending request. Decided requests are rejected
// with ErrBotChatRequestAlreadyDecided.
func (s *BotService) RejectBotChatRequest(ctx context.Context, owner OwnerRef, requestID, rejectedBy int64) (store.BotChatRequest, error) {
	req, err := s.GetBotChatRequest(ctx, owner, requestID)
	if err != nil {
		return store.BotChatRequest{}, err
	}
	if req.Status != "pending" {
		return store.BotChatRequest{}, ErrBotChatRequestAlreadyDecided
	}
	var by sql.NullInt64
	if rejectedBy > 0 {
		by = sql.NullInt64{Int64: rejectedBy, Valid: true}
	}
	row, err := s.q.RejectBotChatRequest(ctx, store.RejectBotChatRequestParams{
		RejectedBy: by,
		ID:         req.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotChatRequest{}, ErrBotChatRequestAlreadyDecided
	}
	return row, err
}
