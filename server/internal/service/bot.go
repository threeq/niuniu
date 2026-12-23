package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

const (
	BotStatusActive   = "active"
	BotStatusPaused   = "paused"
	BotStatusArchived = "archived"

	BotTaskTypeAgent    = "agent"
	BotTaskTypeTerminal = "terminal"

	BotTaskStatusQueued       = "queued"
	BotTaskStatusRunning      = "running"
	BotTaskStatusWaitingHuman = "waiting_human"
	BotTaskStatusDone         = "done"
	BotTaskStatusFailed       = "failed"
	BotTaskStatusArchived     = "archived"

	BotTaskSourceUser       = "user"
	BotTaskSourceBot        = "bot"
	BotTaskSourceAutomation = "automation"
	BotTaskSourceIM         = "im"

	BotRunStatusQueued       = "queued"
	BotRunStatusRunning      = "running"
	BotRunStatusWaitingHuman = "waiting_human"
	BotRunStatusDone         = "done"
	BotRunStatusFailed       = "failed"
	BotRunStatusCancelled    = "cancelled"

	BotTriggerManual     = "manual"
	BotTriggerMessage    = "message"
	BotTriggerBot        = "bot"
	BotTriggerAutomation = "automation"
	BotTriggerIM         = "im"
	BotTriggerWebhook    = "webhook"

	ProjectResolutionExplicit      = "explicit"
	ProjectResolutionBinding       = "binding_default"
	ProjectResolutionBotDefault    = "bot_default"
	ProjectResolutionClarification = "clarification"
)

var (
	ErrBotNotFound          = errors.New("bot not found")
	ErrBotNameRequired      = errors.New("bot name is required")
	ErrBotInvalidOwner      = errors.New("invalid owner")
	ErrBotOwnerMismatch     = errors.New("owner mismatch")
	ErrBotInvalidStatus     = errors.New("invalid bot status")
	ErrBotInvalidSettings   = errors.New("invalid bot settings")
	ErrBotSensitiveSetting  = errors.New("bot settings must not contain secrets")
	ErrBotInvalidProject    = errors.New("invalid project")
	ErrBotProjectNotFound   = errors.New("bot project association not found")
	ErrBotInvalidWorkspace  = errors.New("invalid workspace")
	ErrBotWorkspaceInUse    = errors.New("workspace is already linked to another task")
	ErrBotMainWorkspaceUsed = errors.New("workspace is not available for tasks")
	ErrBotInvalidIssue      = errors.New("invalid issue")
	ErrBotIssueMismatch     = errors.New("issue does not belong to the task project")
	ErrBotInvalidTaskType   = errors.New("invalid task type")
	ErrBotTaskTitleRequired = errors.New("task title is required")
	ErrBotInvalidTaskStatus = errors.New("invalid task status")
	ErrBotInvalidSource     = errors.New("invalid task source")
	ErrBotInvalidMetadata   = errors.New("invalid task metadata")
	ErrBotTaskNotFound      = errors.New("bot task not found")
	ErrBotInvalidTrigger    = errors.New("invalid run trigger type")
	ErrBotInvalidRunStatus  = errors.New("invalid run status")
	ErrBotRunNotFound       = errors.New("bot run not found")

	ErrBotMainWorkspaceUnavailable = errors.New("bot main workspace provisioning is unavailable")
	ErrBotMainWorkspaceManaged     = errors.New("bot main workspace is managed automatically")
)

// ProjectResolution is the outcome of applying the Bot project resolution
// order: explicit -> automation/IM binding default -> Bot default ->
// clarification. An executable Run is only created when ProjectID is set.
type ProjectResolution struct {
	ProjectID           *int64  `json:"project_id,omitempty"`
	Source              string  `json:"source"`
	NeedsClarification  bool    `json:"needs_clarification"`
	CandidateProjectIDs []int64 `json:"candidate_project_ids,omitempty"`
}

// ProjectClarificationError is returned when a project-bound operation cannot
// resolve a target project and must ask the user before creating anything.
type ProjectClarificationError struct {
	Resolution ProjectResolution
}

func (e *ProjectClarificationError) Error() string {
	return "project resolution required"
}

// ResolveProjectInput carries the explicit and binding-level defaults that
// participate in the Bot project resolution order.
type ResolveProjectInput struct {
	ExplicitProjectID     *int64
	BoundDefaultProjectID *int64
}

// BotService owns Bot CRUD, project association, project resolution and the
// base task/run API reused by later task and automation phases.
type BotService struct {
	q          *store.Queries
	db         *store.DB
	authz      *Authz
	workspaces *WorkspaceService
}

func NewBotService(q *store.Queries, db *sql.DB, authz *Authz) *BotService {
	return &BotService{q: q, db: store.Wrap(db), authz: authz}
}

// SetWorkspaceService wires the workspace service used to provision a Bot's
// hidden main-conversation workspace. Required before CreateBot is called.
func (s *BotService) SetWorkspaceService(ws *WorkspaceService) {
	s.workspaces = ws
}

func IsValidBotStatus(s string) bool {
	switch s {
	case BotStatusActive, BotStatusPaused, BotStatusArchived:
		return true
	}
	return false
}

func IsValidBotTaskType(s string) bool {
	return s == BotTaskTypeAgent || s == BotTaskTypeTerminal
}

func IsValidBotTaskStatus(s string) bool {
	switch s {
	case BotTaskStatusQueued, BotTaskStatusRunning, BotTaskStatusWaitingHuman,
		BotTaskStatusDone, BotTaskStatusFailed, BotTaskStatusArchived:
		return true
	}
	return false
}

func IsValidBotTaskSource(s string) bool {
	switch s {
	case BotTaskSourceUser, BotTaskSourceBot, BotTaskSourceAutomation, BotTaskSourceIM:
		return true
	}
	return false
}

func IsValidBotRunStatus(s string) bool {
	switch s {
	case BotRunStatusQueued, BotRunStatusRunning, BotRunStatusWaitingHuman,
		BotRunStatusDone, BotRunStatusFailed, BotRunStatusCancelled:
		return true
	}
	return false
}

func IsValidBotTriggerType(s string) bool {
	switch s {
	case BotTriggerManual, BotTriggerMessage, BotTriggerBot,
		BotTriggerAutomation, BotTriggerIM, BotTriggerWebhook:
		return true
	}
	return false
}

func IsTerminalBotRunStatus(s string) bool {
	return s == BotRunStatusDone || s == BotRunStatusFailed || s == BotRunStatusCancelled
}

func normalizeOwner(owner OwnerRef) error {
	if owner.Type != "user" && owner.Type != "org" {
		return ErrBotInvalidOwner
	}
	if owner.ID < 0 {
		return ErrBotInvalidOwner
	}
	return nil
}

const maxBotSettingsBytes = 64 * 1024

// NormalizeBotSettings validates that raw is a JSON object with no
// secret-looking keys and returns its compact JSON form. Empty input becomes
// "{}".
func NormalizeBotSettings(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if len(raw) > maxBotSettingsBytes {
		return "", ErrBotInvalidSettings
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "", ErrBotInvalidSettings
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return "", ErrBotInvalidSettings
	}
	if containsSensitiveSettingKey(obj) {
		return "", ErrBotSensitiveSetting
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ErrBotInvalidSettings
	}
	return string(b), nil
}

func containsSensitiveSettingKey(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if isSensitiveSettingKey(k) || containsSensitiveSettingKey(child) {
				return true
			}
		}
	case []any:
		for _, child := range t {
			if containsSensitiveSettingKey(child) {
				return true
			}
		}
	}
	return false
}

func isSensitiveSettingKey(k string) bool {
	n := strings.ToLower(k)
	n = strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(n)
	for _, bad := range []string{
		"password", "passwd", "secret", "token", "apikey", "credential",
		"privatekey", "accesskey", "authorization", "cookie", "sessionkey",
	} {
		if strings.Contains(n, bad) {
			return true
		}
	}
	return false
}

// NormalizeBotMetadata validates that raw is a JSON object (task metadata is
// free-form structured data) and returns its compact JSON form.
func NormalizeBotMetadata(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	if len(raw) > maxBotSettingsBytes {
		return "", ErrBotInvalidMetadata
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "", ErrBotInvalidMetadata
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return "", ErrBotInvalidMetadata
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", ErrBotInvalidMetadata
	}
	return string(b), nil
}

func (s *BotService) getBotForOwner(ctx context.Context, owner OwnerRef, id int64) (store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.Bot{}, err
	}
	b, err := s.q.GetBotForOwner(ctx, store.GetBotForOwnerParams{
		ID:        id,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, ErrBotNotFound
	}
	return b, err
}

func (s *BotService) getProjectForOwner(ctx context.Context, owner OwnerRef, projectID int64) (store.Project, error) {
	p, err := s.q.GetProject(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Project{}, ErrBotInvalidProject
	}
	if err != nil {
		return store.Project{}, err
	}
	if p.OwnerType != owner.Type || p.OwnerID != owner.ID {
		return store.Project{}, ErrBotOwnerMismatch
	}
	return p, nil
}

func (s *BotService) getWorkspaceForOwner(ctx context.Context, owner OwnerRef, workspaceID int64) (store.Workspace, error) {
	w, err := s.q.GetWorkspace(ctx, workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Workspace{}, ErrBotInvalidWorkspace
	}
	if err != nil {
		return store.Workspace{}, err
	}
	if w.OwnerType != owner.Type || w.OwnerID != owner.ID {
		return store.Workspace{}, ErrBotOwnerMismatch
	}
	return w, nil
}

func (s *BotService) getIssueProjectIDForOwner(ctx context.Context, owner OwnerRef, issueID int64) (int64, error) {
	var ownerType string
	var ownerID, projectID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT p.owner_type, p.owner_id, p.id
		FROM issues i
		JOIN columns c ON c.id = i.column_id
		JOIN projects p ON p.id = c.project_id
		WHERE i.id = ?`, issueID).Scan(&ownerType, &ownerID, &projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrBotInvalidIssue
	}
	if err != nil {
		return 0, err
	}
	if ownerType != owner.Type || ownerID != owner.ID {
		return 0, ErrBotOwnerMismatch
	}
	return projectID, nil
}

func (s *BotService) ensureMainWorkspaceFree(ctx context.Context, workspaceID, excludeBotID int64) error {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM bots WHERE main_workspace_id = ? AND id != ? LIMIT 1`,
		workspaceID, excludeBotID).Scan(&id)
	if err == nil {
		return ErrBotMainWorkspaceUsed
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *BotService) ensureWorkspaceNotMain(ctx context.Context, workspaceID int64) error {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM bots WHERE main_workspace_id = ? LIMIT 1`, workspaceID).Scan(&id)
	if err == nil {
		return ErrBotMainWorkspaceUsed
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// Bot list filters.
type BotListFilter struct {
	Status string
}

func (s *BotService) ListBots(ctx context.Context, owner OwnerRef, filter BotListFilter) ([]store.Bot, error) {
	if err := normalizeOwner(owner); err != nil {
		return nil, err
	}
	if filter.Status == "" || filter.Status == "all" {
		return s.q.ListBotsByOwner(ctx, store.ListBotsByOwnerParams{
			OwnerType: owner.Type,
			OwnerID:   owner.ID,
		})
	}
	if !IsValidBotStatus(filter.Status) {
		return nil, ErrBotInvalidStatus
	}
	return s.q.ListBotsByOwnerAndStatus(ctx, store.ListBotsByOwnerAndStatusParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		Status:    filter.Status,
	})
}

func (s *BotService) GetBot(ctx context.Context, owner OwnerRef, id int64) (store.Bot, error) {
	return s.getBotForOwner(ctx, owner, id)
}

type CreateBotInput struct {
	Owner            OwnerRef
	Name             string
	Description      string
	Avatar           string
	DefaultProjectID *int64
	MainWorkspaceID  *int64
	Status           string
	Settings         string
	ProjectIDs       []int64
	CreatedBy        *int64
	Language         string
}

func (s *BotService) CreateBot(ctx context.Context, in CreateBotInput) (store.Bot, error) {
	if err := normalizeOwner(in.Owner); err != nil {
		return store.Bot{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return store.Bot{}, ErrBotNameRequired
	}
	status := in.Status
	if status == "" {
		status = BotStatusActive
	}
	if !IsValidBotStatus(status) {
		return store.Bot{}, ErrBotInvalidStatus
	}
	settings, err := NormalizeBotSettings(in.Settings)
	if err != nil {
		return store.Bot{}, err
	}

	var defaultProject sql.NullInt64
	if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, in.Owner, *in.DefaultProjectID); err != nil {
			return store.Bot{}, err
		}
		defaultProject = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
	}
	if in.MainWorkspaceID != nil {
		return store.Bot{}, ErrBotMainWorkspaceManaged
	}
	for _, pid := range in.ProjectIDs {
		if _, err := s.getProjectForOwner(ctx, in.Owner, pid); err != nil {
			return store.Bot{}, err
		}
	}

	mainWS, err := s.provisionMainWorkspace(ctx, in.Owner, name, settings, in.CreatedBy, in.Language)
	if err != nil {
		return store.Bot{}, err
	}
	cleanupMainWS := true
	defer func() {
		if cleanupMainWS && s.workspaces != nil {
			if delErr := s.workspaces.performDelete(ctx, mainWS); delErr != nil {
				slog.Warn("bot create: cleanup main workspace failed", "workspace_id", mainWS.ID, "error", delErr)
			}
		}
	}()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	bot, err := qtx.CreateBot(ctx, store.CreateBotParams{
		OwnerType:        in.Owner.Type,
		OwnerID:          in.Owner.ID,
		Name:             name,
		Description:      in.Description,
		Avatar:           in.Avatar,
		DefaultProjectID: defaultProject,
		MainWorkspaceID:  sql.NullInt64{Int64: mainWS.ID, Valid: true},
		Status:           status,
		Settings:         settings,
	})
	if err != nil {
		return store.Bot{}, err
	}

	seen := make(map[int64]bool, len(in.ProjectIDs)+1)
	for _, pid := range in.ProjectIDs {
		if seen[pid] {
			continue
		}
		seen[pid] = true
		isDefault := int64(0)
		if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == pid {
			isDefault = 1
		}
		if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
			BotID:     bot.ID,
			ProjectID: pid,
			IsDefault: isDefault,
			Role:      "member",
		}); err != nil {
			return store.Bot{}, err
		}
	}
	if bot.DefaultProjectID.Valid && !seen[bot.DefaultProjectID.Int64] {
		if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
			BotID:     bot.ID,
			ProjectID: bot.DefaultProjectID.Int64,
			IsDefault: 1,
			Role:      "member",
		}); err != nil {
			return store.Bot{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	cleanupMainWS = false
	return bot, nil
}

type UpdateBotInput struct {
	Name                *string
	Description         *string
	Avatar              *string
	Status              *string
	Settings            *string
	DefaultProjectID    *int64
	ClearDefaultProject bool
	MainWorkspaceID     *int64
	ClearMainWorkspace  bool
}

func (s *BotService) UpdateBot(ctx context.Context, owner OwnerRef, id int64, in UpdateBotInput) (store.Bot, error) {
	bot, err := s.getBotForOwner(ctx, owner, id)
	if err != nil {
		return store.Bot{}, err
	}
	oldDefault := bot.DefaultProjectID
	defaultChanged := false

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return store.Bot{}, ErrBotNameRequired
		}
		bot.Name = name
	}
	if in.Description != nil {
		bot.Description = *in.Description
	}
	if in.Avatar != nil {
		bot.Avatar = *in.Avatar
	}
	if in.Status != nil {
		if !IsValidBotStatus(*in.Status) {
			return store.Bot{}, ErrBotInvalidStatus
		}
		bot.Status = *in.Status
	}
	if in.Settings != nil {
		settings, err := NormalizeBotSettings(*in.Settings)
		if err != nil {
			return store.Bot{}, err
		}
		bot.Settings = settings
	}
	if in.DefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.DefaultProjectID); err != nil {
			return store.Bot{}, err
		}
		bot.DefaultProjectID = sql.NullInt64{Int64: *in.DefaultProjectID, Valid: true}
		defaultChanged = true
	} else if in.ClearDefaultProject {
		bot.DefaultProjectID = sql.NullInt64{}
		defaultChanged = true
	}
	if in.MainWorkspaceID != nil || in.ClearMainWorkspace {
		return store.Bot{}, ErrBotMainWorkspaceManaged
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	updated, err := qtx.UpdateBot(ctx, store.UpdateBotParams{
		Name:             bot.Name,
		Description:      bot.Description,
		Avatar:           bot.Avatar,
		DefaultProjectID: bot.DefaultProjectID,
		MainWorkspaceID:  bot.MainWorkspaceID,
		Status:           bot.Status,
		Settings:         bot.Settings,
		ID:               bot.ID,
	})
	if err != nil {
		return store.Bot{}, err
	}
	if defaultChanged && (!oldDefault.Valid || !updated.DefaultProjectID.Valid ||
		oldDefault.Int64 != updated.DefaultProjectID.Int64) {
		if err := qtx.ClearBotProjectDefaults(ctx, bot.ID); err != nil {
			return store.Bot{}, err
		}
		if updated.DefaultProjectID.Valid {
			role := "member"
			if existing, gerr := qtx.GetBotProject(ctx, store.GetBotProjectParams{
				BotID: bot.ID, ProjectID: updated.DefaultProjectID.Int64,
			}); gerr == nil {
				role = existing.Role
			}
			if _, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
				BotID:     bot.ID,
				ProjectID: updated.DefaultProjectID.Int64,
				IsDefault: 1,
				Role:      role,
			}); err != nil {
				return store.Bot{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	return updated, nil
}

func (s *BotService) DeleteBot(ctx context.Context, owner OwnerRef, id int64) error {
	bot, err := s.getBotForOwner(ctx, owner, id)
	if err != nil {
		return err
	}
	var mainWS *store.Workspace
	if bot.MainWorkspaceID.Valid {
		if ws, werr := s.q.GetWorkspace(ctx, bot.MainWorkspaceID.Int64); werr == nil {
			mainWS = &ws
		}
	}
	if err := s.q.DeleteBot(ctx, id); err != nil {
		return err
	}
	if mainWS != nil {
		if s.workspaces != nil {
			return s.workspaces.performDelete(ctx, *mainWS)
		}
		return s.q.DeleteWorkspace(ctx, mainWS.ID)
	}
	return nil
}

type AddBotProjectInput struct {
	ProjectID int64
	IsDefault bool
	Role      string
}

func (s *BotService) ListBotProjects(ctx context.Context, owner OwnerRef, botID int64) ([]store.ListBotProjectsRow, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	return s.q.ListBotProjects(ctx, botID)
}

func (s *BotService) AddBotProject(ctx context.Context, owner OwnerRef, botID int64, in AddBotProjectInput) (store.BotProject, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotProject{}, err
	}
	if _, err := s.getProjectForOwner(ctx, owner, in.ProjectID); err != nil {
		return store.BotProject{}, err
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "member"
		if existing, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: in.ProjectID}); err == nil {
			role = existing.Role
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.BotProject{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	if in.IsDefault {
		if err := qtx.ClearBotProjectDefaults(ctx, botID); err != nil {
			return store.BotProject{}, err
		}
	}
	bp, err := qtx.UpsertBotProject(ctx, store.UpsertBotProjectParams{
		BotID:     botID,
		ProjectID: in.ProjectID,
		IsDefault: boolToInt64(in.IsDefault),
		Role:      role,
	})
	if err != nil {
		return store.BotProject{}, err
	}
	if in.IsDefault {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{Int64: in.ProjectID, Valid: true},
			ID:               botID,
		}); err != nil {
			return store.BotProject{}, err
		}
	} else if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == in.ProjectID {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{},
			ID:               botID,
		}); err != nil {
			return store.BotProject{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.BotProject{}, err
	}
	return bp, nil
}

func (s *BotService) RemoveBotProject(ctx context.Context, owner OwnerRef, botID, projectID int64) error {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return err
	}
	if _, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrBotProjectNotFound
		}
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	if err := qtx.RemoveBotProject(ctx, store.RemoveBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		return err
	}
	if bot.DefaultProjectID.Valid && bot.DefaultProjectID.Int64 == projectID {
		if _, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
			DefaultProjectID: sql.NullInt64{},
			ID:               botID,
		}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *BotService) SetBotProjectDefault(ctx context.Context, owner OwnerRef, botID, projectID int64) (store.Bot, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.Bot{}, err
	}
	if _, err := s.getProjectForOwner(ctx, owner, projectID); err != nil {
		return store.Bot{}, err
	}
	if _, err := s.q.GetBotProject(ctx, store.GetBotProjectParams{BotID: botID, ProjectID: projectID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.Bot{}, ErrBotProjectNotFound
		}
		return store.Bot{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Bot{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()
	if err := qtx.ClearBotProjectDefaults(ctx, botID); err != nil {
		return store.Bot{}, err
	}
	if err := qtx.SetBotProjectDefault(ctx, store.SetBotProjectDefaultParams{BotID: botID, ProjectID: projectID}); err != nil {
		return store.Bot{}, err
	}
	updated, err := qtx.UpdateBotDefaultProject(ctx, store.UpdateBotDefaultProjectParams{
		DefaultProjectID: sql.NullInt64{Int64: projectID, Valid: true},
		ID:               botID,
	})
	if err != nil {
		return store.Bot{}, err
	}
	if err := tx.Commit(); err != nil {
		return store.Bot{}, err
	}
	return updated, nil
}

// ResolveProject applies the Bot project resolution order:
// explicit -> automation/IM binding default -> Bot default -> clarification.
func (s *BotService) ResolveProject(ctx context.Context, owner OwnerRef, botID int64, in ResolveProjectInput) (ProjectResolution, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return ProjectResolution{}, err
	}
	if in.ExplicitProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.ExplicitProjectID); err != nil {
			return ProjectResolution{}, err
		}
		id := *in.ExplicitProjectID
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionExplicit}, nil
	}
	if in.BoundDefaultProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.BoundDefaultProjectID); err != nil {
			return ProjectResolution{}, err
		}
		id := *in.BoundDefaultProjectID
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionBinding}, nil
	}
	if bot.DefaultProjectID.Valid {
		if _, err := s.getProjectForOwner(ctx, owner, bot.DefaultProjectID.Int64); err != nil {
			return ProjectResolution{}, err
		}
		id := bot.DefaultProjectID.Int64
		return ProjectResolution{ProjectID: &id, Source: ProjectResolutionBotDefault}, nil
	}
	links, err := s.q.ListBotProjects(ctx, botID)
	if err != nil {
		return ProjectResolution{}, err
	}
	candidates := make([]int64, 0, len(links))
	for _, l := range links {
		candidates = append(candidates, l.ProjectID)
	}
	return ProjectResolution{
		Source:              ProjectResolutionClarification,
		NeedsClarification:  true,
		CandidateProjectIDs: candidates,
	}, nil
}

// Task list filters. An empty Status includes every status unless
// IncludeArchived is false, in which case archived tasks are excluded.
type BotTaskListFilter struct {
	TaskType        string
	Status          string
	IncludeArchived bool
}

type CreateBotTaskInput struct {
	Owner                 OwnerRef
	BotID                 int64
	ProjectID             *int64
	BoundDefaultProjectID *int64
	IssueID               *int64
	WorkspaceID           *int64
	TaskType              string
	Title                 string
	Source                string
	SourceRef             string
	CreatedBy             *int64
	BotRunID              *int64
	Metadata              string
}

func (s *BotService) CreateBotTask(ctx context.Context, in CreateBotTaskInput) (store.BotTask, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return store.BotTask{}, err
	}
	taskType := in.TaskType
	if taskType == "" {
		taskType = BotTaskTypeAgent
	}
	if !IsValidBotTaskType(taskType) {
		return store.BotTask{}, ErrBotInvalidTaskType
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return store.BotTask{}, ErrBotTaskTitleRequired
	}
	source := in.Source
	if source == "" {
		source = BotTaskSourceUser
	}
	if !IsValidBotTaskSource(source) {
		return store.BotTask{}, ErrBotInvalidSource
	}
	metadata, err := NormalizeBotMetadata(in.Metadata)
	if err != nil {
		return store.BotTask{}, err
	}

	resolution, err := s.ResolveProject(ctx, in.Owner, in.BotID, ResolveProjectInput{
		ExplicitProjectID:     in.ProjectID,
		BoundDefaultProjectID: in.BoundDefaultProjectID,
	})
	if err != nil {
		return store.BotTask{}, err
	}
	var projectID sql.NullInt64
	if resolution.NeedsClarification {
		if taskType == BotTaskTypeAgent {
			return store.BotTask{}, &ProjectClarificationError{Resolution: resolution}
		}
	} else if resolution.ProjectID != nil {
		projectID = sql.NullInt64{Int64: *resolution.ProjectID, Valid: true}
	}

	var issueID sql.NullInt64
	if in.IssueID != nil {
		issueProjectID, err := s.getIssueProjectIDForOwner(ctx, in.Owner, *in.IssueID)
		if err != nil {
			return store.BotTask{}, err
		}
		if projectID.Valid && issueProjectID != projectID.Int64 {
			return store.BotTask{}, ErrBotIssueMismatch
		}
		issueID = sql.NullInt64{Int64: *in.IssueID, Valid: true}
	}

	var workspaceID sql.NullInt64
	if in.WorkspaceID != nil {
		if _, err := s.getWorkspaceForOwner(ctx, in.Owner, *in.WorkspaceID); err != nil {
			return store.BotTask{}, err
		}
		if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == *in.WorkspaceID {
			return store.BotTask{}, ErrBotMainWorkspaceUsed
		}
		if err := s.ensureWorkspaceNotMain(ctx, *in.WorkspaceID); err != nil {
			return store.BotTask{}, err
		}
		if _, err := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: *in.WorkspaceID, Valid: true}); err == nil {
			return store.BotTask{}, ErrBotWorkspaceInUse
		} else if !errors.Is(err, sql.ErrNoRows) {
			return store.BotTask{}, err
		}
		workspaceID = sql.NullInt64{Int64: *in.WorkspaceID, Valid: true}
	}

	var createdBy sql.NullInt64
	if in.CreatedBy != nil {
		createdBy = sql.NullInt64{Int64: *in.CreatedBy, Valid: true}
	}
	var botRunID sql.NullInt64
	if in.BotRunID != nil {
		run, err := s.getRunForOwner(ctx, in.Owner, *in.BotRunID)
		if err != nil {
			return store.BotTask{}, err
		}
		if run.BotID != bot.ID {
			return store.BotTask{}, ErrBotRunNotFound
		}
		botRunID = sql.NullInt64{Int64: *in.BotRunID, Valid: true}
	}

	return s.q.CreateBotTask(ctx, store.CreateBotTaskParams{
		BotID:       bot.ID,
		OwnerType:   bot.OwnerType,
		OwnerID:     bot.OwnerID,
		ProjectID:   projectID,
		IssueID:     issueID,
		WorkspaceID: workspaceID,
		TaskType:    taskType,
		Title:       title,
		Status:      BotTaskStatusQueued,
		Source:      source,
		SourceRef:   in.SourceRef,
		CreatedBy:   createdBy,
		BotRunID:    botRunID,
		Metadata:    metadata,
	})
}

func (s *BotService) ListBotTasks(ctx context.Context, owner OwnerRef, botID int64, filter BotTaskListFilter) ([]store.BotTask, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if filter.TaskType != "" && !IsValidBotTaskType(filter.TaskType) {
		return nil, ErrBotInvalidTaskType
	}
	if filter.Status != "" && !IsValidBotTaskStatus(filter.Status) {
		return nil, ErrBotInvalidTaskStatus
	}
	tasks, err := s.q.ListBotTasksByBotForOwner(ctx, store.ListBotTasksByBotForOwnerParams{
		BotID:     botID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]store.BotTask, 0, len(tasks))
	for _, t := range tasks {
		if filter.TaskType != "" && t.TaskType != filter.TaskType {
			continue
		}
		if filter.Status != "" {
			if t.Status != filter.Status {
				continue
			}
		} else if !filter.IncludeArchived && t.Status == BotTaskStatusArchived {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *BotService) ListBotTasksByProject(ctx context.Context, owner OwnerRef, projectID int64) ([]store.BotTask, error) {
	if _, err := s.getProjectForOwner(ctx, owner, projectID); err != nil {
		return nil, err
	}
	tasks, err := s.q.ListBotTasksByProject(ctx, sql.NullInt64{Int64: projectID, Valid: true})
	if err != nil {
		return nil, err
	}
	out := make([]store.BotTask, 0, len(tasks))
	for _, t := range tasks {
		if t.OwnerType == owner.Type && t.OwnerID == owner.ID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *BotService) getTaskForBot(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.BotTask, error) {
	task, err := s.q.GetBotTaskForOwner(ctx, store.GetBotTaskForOwnerParams{
		ID:        taskID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotTask{}, ErrBotTaskNotFound
	}
	if err != nil {
		return store.BotTask{}, err
	}
	if task.BotID != botID {
		return store.BotTask{}, ErrBotTaskNotFound
	}
	return task, nil
}

func (s *BotService) GetBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) (store.BotTask, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotTask{}, err
	}
	return s.getTaskForBot(ctx, owner, botID, taskID)
}

type UpdateBotTaskInput struct {
	Title     *string
	ProjectID *int64
	IssueID   *int64
	Status    *string
	Metadata  *string
}

func (s *BotService) UpdateBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64, in UpdateBotTaskInput) (store.BotTask, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotTask{}, err
	}
	cur, err := s.getTaskForBot(ctx, owner, botID, taskID)
	if err != nil {
		return store.BotTask{}, err
	}

	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return store.BotTask{}, ErrBotTaskTitleRequired
		}
		cur.Title = title
	}
	if in.Metadata != nil {
		metadata, err := NormalizeBotMetadata(*in.Metadata)
		if err != nil {
			return store.BotTask{}, err
		}
		cur.Metadata = metadata
	}
	if in.ProjectID != nil {
		if _, err := s.getProjectForOwner(ctx, owner, *in.ProjectID); err != nil {
			return store.BotTask{}, err
		}
		cur.ProjectID = sql.NullInt64{Int64: *in.ProjectID, Valid: true}
	}
	if in.IssueID != nil {
		issueProjectID, err := s.getIssueProjectIDForOwner(ctx, owner, *in.IssueID)
		if err != nil {
			return store.BotTask{}, err
		}
		if cur.ProjectID.Valid && issueProjectID != cur.ProjectID.Int64 {
			return store.BotTask{}, ErrBotIssueMismatch
		}
		cur.IssueID = sql.NullInt64{Int64: *in.IssueID, Valid: true}
	}
	if in.Status != nil && !IsValidBotTaskStatus(*in.Status) {
		return store.BotTask{}, ErrBotInvalidTaskStatus
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.BotTask{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	updated, err := qtx.UpdateBotTask(ctx, store.UpdateBotTaskParams{
		Title:     cur.Title,
		ProjectID: cur.ProjectID,
		IssueID:   cur.IssueID,
		Metadata:  cur.Metadata,
		ID:        cur.ID,
	})
	if err != nil {
		return store.BotTask{}, err
	}
	if in.Status != nil {
		status := *in.Status
		switch {
		case status == BotTaskStatusArchived:
			updated, err = qtx.ArchiveBotTask(ctx, cur.ID)
		case cur.Status == BotTaskStatusArchived:
			updated, err = qtx.RestoreBotTask(ctx, store.RestoreBotTaskParams{Status: status, ID: cur.ID})
		default:
			updated, err = qtx.UpdateBotTaskStatus(ctx, store.UpdateBotTaskStatusParams{Status: status, ID: cur.ID})
		}
		if err != nil {
			return store.BotTask{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.BotTask{}, err
	}
	return updated, nil
}

func (s *BotService) SetBotTaskWorkspace(ctx context.Context, owner OwnerRef, botID, taskID int64, workspaceID *int64) (store.BotTask, error) {
	bot, err := s.getBotForOwner(ctx, owner, botID)
	if err != nil {
		return store.BotTask{}, err
	}
	if _, err := s.getTaskForBot(ctx, owner, botID, taskID); err != nil {
		return store.BotTask{}, err
	}
	var ws sql.NullInt64
	if workspaceID != nil {
		if _, err := s.getWorkspaceForOwner(ctx, owner, *workspaceID); err != nil {
			return store.BotTask{}, err
		}
		if bot.MainWorkspaceID.Valid && bot.MainWorkspaceID.Int64 == *workspaceID {
			return store.BotTask{}, ErrBotMainWorkspaceUsed
		}
		if err := s.ensureWorkspaceNotMain(ctx, *workspaceID); err != nil {
			return store.BotTask{}, err
		}
		existing, err := s.q.GetBotTaskByWorkspace(ctx, sql.NullInt64{Int64: *workspaceID, Valid: true})
		if err == nil && existing.ID != taskID {
			return store.BotTask{}, ErrBotWorkspaceInUse
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return store.BotTask{}, err
		}
		ws = sql.NullInt64{Int64: *workspaceID, Valid: true}
	}
	return s.q.SetBotTaskWorkspace(ctx, store.SetBotTaskWorkspaceParams{WorkspaceID: ws, ID: taskID})
}

func (s *BotService) DeleteBotTask(ctx context.Context, owner OwnerRef, botID, taskID int64) error {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return err
	}
	if _, err := s.getTaskForBot(ctx, owner, botID, taskID); err != nil {
		return err
	}
	return s.q.DeleteBotTask(ctx, taskID)
}

type CreateBotRunInput struct {
	Owner                 OwnerRef
	BotID                 int64
	TaskID                *int64
	ExplicitProjectID     *int64
	BoundDefaultProjectID *int64
	TriggerType           string
	TriggerRef            string
	InputSummary          string
	AssetVersionDigest    string
	TraceID               string
}

func (s *BotService) CreateBotRun(ctx context.Context, in CreateBotRunInput) (store.BotRun, error) {
	bot, err := s.getBotForOwner(ctx, in.Owner, in.BotID)
	if err != nil {
		return store.BotRun{}, err
	}
	trigger := in.TriggerType
	if trigger == "" {
		trigger = BotTriggerManual
	}
	if !IsValidBotTriggerType(trigger) {
		return store.BotRun{}, ErrBotInvalidTrigger
	}

	var taskID sql.NullInt64
	explicit := in.ExplicitProjectID
	if in.TaskID != nil {
		task, err := s.getTaskForBot(ctx, in.Owner, in.BotID, *in.TaskID)
		if err != nil {
			return store.BotRun{}, err
		}
		taskID = sql.NullInt64{Int64: task.ID, Valid: true}
		if explicit == nil && task.ProjectID.Valid {
			pid := task.ProjectID.Int64
			explicit = &pid
		}
	}

	resolution, err := s.ResolveProject(ctx, in.Owner, in.BotID, ResolveProjectInput{
		ExplicitProjectID:     explicit,
		BoundDefaultProjectID: in.BoundDefaultProjectID,
	})
	if err != nil {
		return store.BotRun{}, err
	}
	if resolution.NeedsClarification || resolution.ProjectID == nil {
		return store.BotRun{}, &ProjectClarificationError{Resolution: resolution}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.BotRun{}, err
	}
	defer tx.Rollback()
	qtx := tx.Queries()

	run, err := qtx.CreateBotRun(ctx, store.CreateBotRunParams{
		BotID:              bot.ID,
		TaskID:             taskID,
		ProjectID:          *resolution.ProjectID,
		TriggerType:        trigger,
		TriggerRef:         in.TriggerRef,
		Status:             BotRunStatusQueued,
		InputSummary:       in.InputSummary,
		AssetVersionDigest: in.AssetVersionDigest,
		TraceID:            in.TraceID,
	})
	if err != nil {
		return store.BotRun{}, err
	}
	if taskID.Valid {
		if _, err := qtx.SetBotTaskRun(ctx, store.SetBotTaskRunParams{
			BotRunID: sql.NullInt64{Int64: run.ID, Valid: true},
			ID:       taskID.Int64,
		}); err != nil {
			return store.BotRun{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return store.BotRun{}, err
	}
	return run, nil
}

func (s *BotService) getRunForOwner(ctx context.Context, owner OwnerRef, runID int64) (store.BotRun, error) {
	if err := normalizeOwner(owner); err != nil {
		return store.BotRun{}, err
	}
	run, err := s.q.GetBotRunForOwner(ctx, store.GetBotRunForOwnerParams{
		ID:        runID,
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return store.BotRun{}, ErrBotRunNotFound
	}
	return run, err
}

func (s *BotService) GetBotRun(ctx context.Context, owner OwnerRef, botID, runID int64) (store.BotRun, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotRun{}, err
	}
	run, err := s.getRunForOwner(ctx, owner, runID)
	if err != nil {
		return store.BotRun{}, err
	}
	if run.BotID != botID {
		return store.BotRun{}, ErrBotRunNotFound
	}
	return run, nil
}

type BotRunListFilter struct {
	TaskID *int64
	Status string
}

func (s *BotService) ListBotRuns(ctx context.Context, owner OwnerRef, botID int64, filter BotRunListFilter) ([]store.BotRun, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return nil, err
	}
	if filter.TaskID != nil {
		if _, err := s.getTaskForBot(ctx, owner, botID, *filter.TaskID); err != nil {
			return nil, err
		}
	}
	if filter.Status != "" && !IsValidBotRunStatus(filter.Status) {
		return nil, ErrBotInvalidRunStatus
	}
	runs, err := s.q.ListBotRunsByBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	out := make([]store.BotRun, 0, len(runs))
	for _, r := range runs {
		if filter.TaskID != nil && (!r.TaskID.Valid || r.TaskID.Int64 != *filter.TaskID) {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

type UpdateBotRunInput struct {
	Status              string
	OutputSummary       *string
	Error               *string
	CostUSD             *float64
	InputTokens         *int64
	OutputTokens        *int64
	CacheCreationTokens *int64
	CacheReadTokens     *int64
}

func (s *BotService) UpdateBotRunStatus(ctx context.Context, owner OwnerRef, botID, runID int64, in UpdateBotRunInput) (store.BotRun, error) {
	if _, err := s.getBotForOwner(ctx, owner, botID); err != nil {
		return store.BotRun{}, err
	}
	run, err := s.getRunForOwner(ctx, owner, runID)
	if err != nil {
		return store.BotRun{}, err
	}
	if run.BotID != botID {
		return store.BotRun{}, ErrBotRunNotFound
	}
	if !IsValidBotRunStatus(in.Status) {
		return store.BotRun{}, ErrBotInvalidRunStatus
	}

	output := run.OutputSummary
	if in.OutputSummary != nil {
		output = *in.OutputSummary
	}
	errText := run.Error
	if in.Error != nil {
		errText = *in.Error
	}
	cost := run.CostUsd
	if in.CostUSD != nil {
		cost = *in.CostUSD
	}
	inputTokens := run.InputTokens
	if in.InputTokens != nil {
		inputTokens = *in.InputTokens
	}
	outputTokens := run.OutputTokens
	if in.OutputTokens != nil {
		outputTokens = *in.OutputTokens
	}
	cacheCreate := run.CacheCreationTokens
	if in.CacheCreationTokens != nil {
		cacheCreate = *in.CacheCreationTokens
	}
	cacheRead := run.CacheReadTokens
	if in.CacheReadTokens != nil {
		cacheRead = *in.CacheReadTokens
	}

	if IsTerminalBotRunStatus(in.Status) {
		return s.q.FinishBotRun(ctx, store.FinishBotRunParams{
			Status:              in.Status,
			OutputSummary:       output,
			Error:               errText,
			CostUsd:             cost,
			InputTokens:         inputTokens,
			OutputTokens:        outputTokens,
			CacheCreationTokens: cacheCreate,
			CacheReadTokens:     cacheRead,
			ID:                  runID,
		})
	}
	if in.Status == BotRunStatusRunning {
		if run.Status != BotRunStatusRunning {
			if _, err := s.q.StartBotRun(ctx, runID); err != nil {
				return store.BotRun{}, err
			}
		}
	}
	return s.q.UpdateBotRun(ctx, store.UpdateBotRunParams{
		Status:        in.Status,
		OutputSummary: output,
		Error:         errText,
		CostUsd:       cost,
		InputTokens:   inputTokens,
		OutputTokens:  outputTokens,
		ID:            runID,
	})
}
