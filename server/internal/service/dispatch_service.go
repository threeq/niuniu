package service

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/store"
)

// ErrTaskNotInProject means the session targeted for deletion does not belong
// to the project the caller is scoped to (a shared bot must never delete
// another project's task). Callers surface it as a de-jargonized "not found".
var ErrTaskNotInProject = errors.New("task not in project")

// DispatchService is the project-parameterized routing core. RouteInProject
// generalizes "continue-or-create session" so any project — a managed-task
// backing project, an IM-bot bound project, etc. — shares one code path.
type DispatchService struct {
	workspace *SessionService
	q         *store.Queries
}

// NewDispatchService wires the routing core.
func NewDispatchService(workspace *SessionService, q *store.Queries) *DispatchService {
	return &DispatchService{workspace: workspace, q: q}
}

// PlanTarget is the resolved destination of a routed message: the session
// (with its project) the message belongs to.
type PlanTarget struct {
	SessionID   int64
	WorkspaceID int64 // alias of SessionID for legacy callers
	ProjectID   int64
	Title       string
	IsNew       bool
}

// RouteHint tunes RouteInProject's continue-vs-new decision.
type RouteHint struct {
	// ForceNew skips continuation and always creates a fresh task.
	ForceNew bool
	// ActiveSessionID, when >0 and still open in the project, continues that
	// session without scanning.
	ActiveSessionID int64
	// ActiveIssueID is the legacy alias for ActiveSessionID.
	ActiveIssueID int64
	// TitleHint overrides the derived title for a newly created task.
	TitleHint string
	// Language seeds the session CLAUDE.md "User Language" directive.
	Language string
	// PermissionMode overrides the created session's NIUNIU_PERMISSION_MODE.
	PermissionMode string
}

// PlanCreateOpts are the lower-level knobs for CreatePlanInProject.
type PlanCreateOpts struct {
	Language       string
	NoRepo         bool
	Repos          []RepoBranch
	CreatedBy      *int64
	PermissionMode string
}

// RouteInProject decides whether a message continues an existing session in
// projectID or starts a new one.
func (s *DispatchService) RouteInProject(ctx context.Context, owner OwnerRef, projectID int64, text string, hint RouteHint) (PlanTarget, error) {
	if !hint.ForceNew {
		activeID := hint.ActiveSessionID
		if activeID <= 0 {
			activeID = hint.ActiveIssueID
		}
		if activeID > 0 {
			if t, ok := s.planForSession(ctx, projectID, activeID); ok {
				return t, nil
			}
		}
	}

	repos, err := s.projectRepoBranches(ctx, projectID)
	if err != nil {
		return PlanTarget{}, err
	}
	return s.CreatePlanInProject(ctx, owner, projectID, text, hint.TitleHint, 0, PlanCreateOpts{
		Language:       hint.Language,
		NoRepo:         len(repos) == 0,
		Repos:          repos,
		PermissionMode: hint.PermissionMode,
	})
}

// CreatePlanInProject provisions one agent Session in the given project.
func (s *DispatchService) CreatePlanInProject(ctx context.Context, owner OwnerRef, projectID int64, description, titleHint string, parentSessionID int64, opts PlanCreateOpts) (PlanTarget, error) {
	title := strings.TrimSpace(titleHint)
	if title == "" {
		title = DeriveTaskTitle(description)
	}
	var parent *int64
	if parentSessionID > 0 {
		parent = &parentSessionID
	}
	pid := projectID
	result, err := s.workspace.Create(ctx, CreateSessionInput{
		ProjectID:       &pid,
		Kind:            SessionKindAgent,
		Name:            title,
		GoalCondition:   strings.TrimSpace(description),
		ParentSessionID: parent,
		Source:          "task",
		OwnerType:       owner.Type,
		OwnerID:         owner.ID,
		CreatedBy:       opts.CreatedBy,
		NoRepo:          opts.NoRepo,
		Repos:           opts.Repos,
		Language:        opts.Language,
		PermissionMode:  opts.PermissionMode,
	})
	if err != nil {
		return PlanTarget{}, err
	}
	return PlanTarget{
		SessionID:   result.Workspace.ID,
		WorkspaceID: result.Workspace.ID,
		ProjectID:   projectID,
		Title:       title,
		IsNew:       true,
	}, nil
}

// DeleteTask removes sessionID after verifying it belongs to projectID.
func (s *DispatchService) DeleteTask(ctx context.Context, projectID, sessionID int64, stop func(context.Context, int64)) error {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if !sess.ProjectID.Valid || sess.ProjectID.Int64 != projectID {
		return ErrTaskNotInProject
	}
	if stop != nil {
		stop(ctx, sess.ID)
	}
	return s.workspace.Delete(ctx, sess.ID)
}

func (s *DispatchService) planForSession(ctx context.Context, projectID, sessionID int64) (PlanTarget, bool) {
	sess, err := s.q.GetSession(ctx, sessionID)
	if err != nil {
		return PlanTarget{}, false
	}
	if !sess.ProjectID.Valid || sess.ProjectID.Int64 != projectID {
		return PlanTarget{}, false
	}
	if sess.Kind == SessionKindMain || sess.Status == SessionStatusArchived {
		return PlanTarget{}, false
	}
	return PlanTarget{
		SessionID:   sess.ID,
		WorkspaceID: sess.ID,
		ProjectID:   projectID,
		Title:       sess.Title,
	}, true
}

// projectRepoBranches builds the RepoBranch list for a project's attached
// repositories (each forked from its configured default branch).
func (s *DispatchService) projectRepoBranches(ctx context.Context, projectID int64) ([]RepoBranch, error) {
	rows, err := s.q.ListProjectRepositories(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	repos := make([]RepoBranch, 0, len(rows))
	for _, r := range rows {
		branch := strings.TrimSpace(r.ProjectDefaultBranch)
		if branch == "" {
			branch = strings.TrimSpace(r.RepoDefaultBranch.String)
		}
		repos = append(repos, RepoBranch{RepoID: r.RepositoryID, Branch: branch, Base: branch})
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].RepoID < repos[j].RepoID })
	return repos, nil
}

// DeriveTaskTitle makes a short task title from a free-form description.
func DeriveTaskTitle(description string) string {
	title := description
	if idx := strings.IndexAny(title, "\r\n"); idx >= 0 {
		title = title[:idx]
	}
	title = strings.TrimSpace(title)
	const maxRunes = 40
	runes := []rune(title)
	if len(runes) > maxRunes {
		title = string(runes[:maxRunes]) + "…"
	}
	if title == "" {
		title = "新任务"
	}
	return title
}
