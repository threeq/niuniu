package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// Legacy project-level Agent employee / observe / intake compatibility
// (IM convergence task #26).
//
// The old model attached observation to a project-routed im_bot_chat
// (im_bot_chats.agent_mode = observe, intake_mode = observe/auto) and produced
// intake decisions / project issues / workspaces. The new model attaches the
// same behaviour to a Bot observe binding (bot_chat_bindings.purpose=observe)
// with the project as default context, producing Bot tasks, Bot memories and
// Bot audit events.
//
// Migration is additive and non-destructive: legacy rows are kept, existing
// APIs keep working, and once an observe binding exists for the chat the
// legacy employee loop skips it (offline scoping) so the two pipelines never
// process the same message twice.

// LegacyObserveCompatConfig is the pure mapping from legacy chat flags to the
// Bot observe config.
type LegacyObserveCompatConfig struct {
	ShouldObserve    bool
	ProactiveEnabled bool
	RespondMode      string
	LegacyAgentMode  string
	LegacyIntakeMode string
}

// MapLegacyObserveConfig maps a legacy im_bot_chats row onto Bot observe mode.
func MapLegacyObserveConfig(chat store.ImBotChat) LegacyObserveCompatConfig {
	agentMode := normalizeAgentMode(chat.AgentMode)
	intakeMode := normalizeIntakeMode(chat.IntakeMode)
	shouldObserve := agentMode == AgentModeObserve || strings.TrimSpace(chat.IntakeMode) == IntakeModeObserve || intakeMode == IntakeModeAuto
	proactive := agentMode == AgentModeObserve && intakeMode == IntakeModeAuto
	return LegacyObserveCompatConfig{
		ShouldObserve:    shouldObserve,
		ProactiveEnabled: proactive,
		RespondMode:      BotObserveRespondModeTask,
		LegacyAgentMode:  chat.AgentMode,
		LegacyIntakeMode: chat.IntakeMode,
	}
}

// LegacyObserveCompatConfig builds the BotObserveConfig used when migrating a
// legacy observe chat. It starts from the safe defaults, enables proactive
// evaluation only when the legacy chat had the old proactive employee active,
// and records substantive outputs into Bot memory + audit.
func LegacyObserveCompatBotConfig(chat store.ImBotChat) BotObserveConfig {
	m := MapLegacyObserveConfig(chat)
	cfg := DefaultBotObserveConfig()
	cfg.RespondMode = m.RespondMode
	cfg.ProactiveEnabled = m.ProactiveEnabled
	cfg.RecordMemory = true
	return EffectiveBotObserveConfig(cfg)
}

// LegacyObserveMigrationItem reports one migrated legacy chat.
type LegacyObserveMigrationItem struct {
	ChatID         int64  `json:"chat_id"`
	ChannelID      int64  `json:"channel_id"`
	ProjectID      *int64 `json:"project_id,omitempty"`
	BotID          int64  `json:"bot_id"`
	BindingID      int64  `json:"binding_id"`
	ChatExtID      string `json:"chat_ext_id"`
	Proactive      bool   `json:"proactive_enabled"`
	CreatedBinding bool   `json:"created_binding"`
	CreatedBot     bool   `json:"created_bot"`
}

// LegacyObserveMigrationReport summarizes a migration run.
type LegacyObserveMigrationReport struct {
	Items   []LegacyObserveMigrationItem `json:"items"`
	Skipped int                          `json:"skipped"`
}

// HasObserveBindingForLegacyChat reports whether any enabled Bot observe
// binding already owns this channel/chat (so legacy employee processing should
// stay offline for it).
func (s *BotService) HasObserveBindingForLegacyChat(ctx context.Context, channelID int64, chatExtID string) bool {
	if s.db == nil || channelID <= 0 {
		return false
	}
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM bot_chat_bindings
		 WHERE channel_id = ? AND purpose = ? AND enabled = 1
		   AND (external_chat_id = '' OR external_chat_id = ?)
		 LIMIT 1`,
		channelID, BotChatBindingPurposeObserve, strings.TrimSpace(chatExtID)).Scan(&one)
	return err == nil
}

// MigrateLegacyObserveChats maps legacy project-level observe/employee chats
// for an owner onto Bot observe bindings. targetBotID pins the destination Bot
// when non-nil; otherwise the Bot linked to the chat's project is preferred and
// a compatibility Bot is created lazily when none exists. Idempotent: an
// existing observe binding for the same Bot/channel/chat is reused.
func (s *BotService) MigrateLegacyObserveChats(ctx context.Context, owner OwnerRef, targetBotID *int64) (LegacyObserveMigrationReport, error) {
	if err := normalizeOwner(owner); err != nil {
		return LegacyObserveMigrationReport{}, err
	}
	if s.db == nil {
		return LegacyObserveMigrationReport{}, errors.New("bot observe: database unavailable")
	}
	if targetBotID != nil {
		if _, err := s.getBotForOwner(ctx, owner, *targetBotID); err != nil {
			return LegacyObserveMigrationReport{}, err
		}
	}
	type legacyChat struct {
		ID         int64
		ChannelID  int64
		ProjectID  sql.NullInt64
		ChatExtID  string
		ChatName   string
		AgentMode  string
		IntakeMode string
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.id, c.channel_id, c.project_id, c.chat_ext_id, c.chat_name, c.agent_mode, c.intake_mode
		 FROM im_bot_chats c
		 JOIN im_bot_channels ch ON ch.id = c.channel_id
		 WHERE ch.owner_type = ? AND ch.owner_id = ? AND c.status = 'active'
		   AND (c.agent_mode = 'observe' OR c.intake_mode IN ('observe','auto'))
		 ORDER BY c.id ASC`,
		owner.Type, owner.ID)
	if err != nil {
		return LegacyObserveMigrationReport{}, err
	}
	var chats []legacyChat
	for rows.Next() {
		var c legacyChat
		if err := rows.Scan(&c.ID, &c.ChannelID, &c.ProjectID, &c.ChatExtID, &c.ChatName, &c.AgentMode, &c.IntakeMode); err != nil {
			rows.Close()
			return LegacyObserveMigrationReport{}, err
		}
		chats = append(chats, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return LegacyObserveMigrationReport{}, err
	}

	report := LegacyObserveMigrationReport{Items: make([]LegacyObserveMigrationItem, 0, len(chats))}
	for _, c := range chats {
		legacy := store.ImBotChat{
			ID: c.ID, ChannelID: c.ChannelID, ProjectID: c.ProjectID,
			ChatExtID: c.ChatExtID, ChatName: c.ChatName,
			AgentMode: c.AgentMode, IntakeMode: c.IntakeMode,
		}
		mapping := MapLegacyObserveConfig(legacy)
		if !mapping.ShouldObserve {
			report.Skipped++
			continue
		}
		botID := int64(0)
		createdBot := false
		if targetBotID != nil {
			botID = *targetBotID
		} else {
			found, ferr := s.findLegacyCompatBot(ctx, owner, c.ID, c.ProjectID)
			if ferr != nil {
				return report, ferr
			}
			if found == 0 {
				created, cerr := s.createLegacyCompatBot(ctx, owner, c.ID, c.ProjectID, c.ChatName, c.ChatExtID)
				if cerr != nil {
					slog.Warn("bot observe compat: create compat bot failed", "chat", c.ID, "error", cerr)
					report.Skipped++
					continue
				}
				found = created.ID
				createdBot = true
			}
			botID = found
		}
		var projectPtr *int64
		if c.ProjectID.Valid {
			v := c.ProjectID.Int64
			projectPtr = &v
		}
		cfgJSON, _ := json.Marshal(LegacyObserveCompatBotConfig(legacy))
		// Reuse an existing observe binding if present.
		existing, derr := s.q.FindBotChatBindingDuplicate(ctx, store.FindBotChatBindingDuplicateParams{
			BotID: botID, ChannelID: c.ChannelID, ExternalChatID: c.ChatExtID,
			ExternalThreadID: "", Purpose: BotChatBindingPurposeObserve,
		})
		if derr == nil {
			// Refresh the config on the existing binding but preserve data.
			if _, uerr := s.q.UpdateBotChatBinding(ctx, store.UpdateBotChatBindingParams{
				ExternalChatID: existing.ExternalChatID, ExternalThreadID: existing.ExternalThreadID,
				Purpose: existing.Purpose, DefaultProjectID: existing.DefaultProjectID,
				Allowlist: existing.Allowlist, Enabled: 1, ID: existing.ID, BotID: botID,
			}); uerr == nil {
				_ = s.saveBotObserveConfigRow(ctx, botID, existing.ID, string(cfgJSON))
			}
			report.Items = append(report.Items, LegacyObserveMigrationItem{
				ChatID: c.ID, ChannelID: c.ChannelID, ProjectID: projectPtr, BotID: botID,
				BindingID: existing.ID, ChatExtID: c.ChatExtID, Proactive: mapping.ProactiveEnabled,
				CreatedBinding: false, CreatedBot: false,
			})
			continue
		}
		if !errors.Is(derr, sql.ErrNoRows) {
			return report, derr
		}
		binding, cerr := s.CreateBotChatBinding(ctx, owner, botID, CreateBotChatBindingInput{
			ChannelID:        c.ChannelID,
			ExternalChatID:   c.ChatExtID,
			Purpose:          BotChatBindingPurposeObserve,
			DefaultProjectID: projectPtr,
			Allowlist:        json.RawMessage(`[]`),
			ObserveConfig:    cfgJSON,
		})
		if cerr != nil {
			slog.Warn("bot observe compat: create observe binding failed", "chat", c.ID, "error", cerr)
			report.Skipped++
			continue
		}
		report.Items = append(report.Items, LegacyObserveMigrationItem{
			ChatID: c.ID, ChannelID: c.ChannelID, ProjectID: projectPtr, BotID: botID,
			BindingID: binding.ID, ChatExtID: c.ChatExtID, Proactive: mapping.ProactiveEnabled,
			CreatedBinding: true, CreatedBot: createdBot,
		})
	}
	return report, nil
}

func (s *BotService) findLegacyCompatBot(ctx context.Context, owner OwnerRef, chatID int64, projectID sql.NullInt64) (int64, error) {
	// 1. A Bot already linked to the chat's project (bot default or bot_projects).
	if projectID.Valid {
		var id int64
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM bots
			 WHERE owner_type = ? AND owner_id = ? AND status != 'archived'
			   AND (default_project_id = ? OR EXISTS (
			     SELECT 1 FROM bot_projects bp WHERE bp.bot_id = bots.id AND bp.project_id = ?
			   ))
			 ORDER BY id ASC LIMIT 1`,
			owner.Type, owner.ID, projectID.Int64, projectID.Int64).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
	}
	// 2. A previously created compatibility Bot for this owner/chat.
	bots, err := s.ListBots(ctx, owner, BotListFilter{})
	if err != nil {
		return 0, err
	}
	for _, b := range bots {
		if b.Status == BotStatusArchived {
			continue
		}
		var settings map[string]any
		if json.Unmarshal([]byte(b.Settings), &settings) != nil {
			continue
		}
		if ok, _ := settings["legacy_observe_compat"].(bool); !ok {
			continue
		}
		if id, ok := anyToInt64(settings["legacy_im_chat_id"]); ok && id == chatID {
			return b.ID, nil
		}
	}
	return 0, nil
}

func (s *BotService) createLegacyCompatBot(ctx context.Context, owner OwnerRef, chatID int64, projectID sql.NullInt64, chatName, chatExtID string) (store.Bot, error) {
	var defaultProject *int64
	if projectID.Valid {
		v := projectID.Int64
		defaultProject = &v
	}
	label := strings.TrimSpace(chatName)
	if label == "" {
		label = strings.TrimSpace(chatExtID)
	}
	if label == "" {
		label = fmt.Sprintf("#%d", chatID)
	}
	if projectID.Valid {
		if p, err := s.getProjectForOwner(ctx, owner, projectID.Int64); err == nil && strings.TrimSpace(p.Name) != "" {
			label = p.Name
		}
	}
	settings, _ := json.Marshal(map[string]any{
		"legacy_observe_compat": true,
		"legacy_im_chat_id":     chatID,
		"legacy_project_id":     nullableInt64Pointer(projectID),
	})
	in := CreateBotInput{
		Owner:            owner,
		Name:             "IM 观察者 · " + label,
		Description:      "由旧项目级 Agent 员工 / observe 配置迁移而来（Bot observe 兼容适配层）",
		DefaultProjectID: defaultProject,
		Settings:         string(settings),
	}
	return s.CreateBot(ctx, in)
}

func nullableInt64Pointer(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	n := v.Int64
	return &n
}

// LegacyObserveCompatHint returns a migration hint for the legacy Agent-employee
// chat API surface. It is purely informational and never mutates data.
func LegacyObserveCompatHint(chat store.ImBotChat) map[string]any {
	m := MapLegacyObserveConfig(chat)
	return map[string]any{
		"deprecated":        true,
		"replacement":       "Bot observe binding (purpose=observe)",
		"should_observe":    m.ShouldObserve,
		"proactive_enabled": m.ProactiveEnabled,
		"migrate_endpoint":  "/api/bots/:id/observe/migrate-legacy",
	}
}
