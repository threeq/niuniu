package api

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/service"
)

type ReviewHandler struct {
	reviewSvc    *service.ReviewService
	sessionSvc *service.SessionService
	Authz        *service.Authz
}

func NewReviewHandler(reviewSvc *service.ReviewService, sessionSvc *service.SessionService) *ReviewHandler {
	return &ReviewHandler{
		reviewSvc:    reviewSvc,
		sessionSvc: sessionSvc,
	}
}

// GetDiff returns the aggregated diff for all repositories in a workspace.
// @Summary      Get workspace diff
// @Description  Get aggregated diff for all repositories in a workspace
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {array}   service.RepoDiff
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/diff [get]
func (h *ReviewHandler) GetDiff(c *gin.Context) {
	workspaceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	// The local-runner sync (#472) fetches with ?patch=1 to get full raw_patch
	// for every file (including resolved repos), which it applies into the bound
	// directory. The SPA list view omits the param and gets the lean summary.
	var diff []service.RepoDiff
	if c.Query("patch") == "1" {
		diff, err = h.reviewSvc.GetDiffWithPatch(c.Request.Context(), workspaceID)
	} else {
		diff, err = h.reviewSvc.GetDiff(c.Request.Context(), workspaceID)
	}
	if err != nil {
		InternalError(c, err)
		return
	}

	c.JSON(http.StatusOK, diff)
}

// GetRepoDiff returns the diff for a specific repository in a workspace.
// @Summary      Get repository diff
// @Description  Get diff for a specific repository in a workspace
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id        path      string  true  "Workspace ID"
// @Param        repo_id   path      string  true  "Repository ID"
// @Success      200  {object}  interface{}
// @Failure      404  {object}  Error
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/repositories/{repo_id}/diff [get]
func (h *ReviewHandler) GetRepoDiff(c *gin.Context) {
	workspaceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}
	repoID, err := strconv.ParseInt(c.Param("repo_id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid repository ID")
		return
	}

	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	diff, err := h.reviewSvc.GetRepoDiff(c.Request.Context(), workspaceID, repoID)
	if err != nil {
		slog.Warn("GetRepoDiff failed", "workspaceID", workspaceID, "repoID", repoID, "error", err)
		NotFound(c, "WORKSPACE_REPOSITORY")
		return
	}

	c.JSON(http.StatusOK, diff)
}

// ListComments returns all comments for a workspace.
// @Summary      List comments
// @Description  Get all comments for a workspace
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Workspace ID"
// @Success      200  {array}   CommentResponse
// @Failure      500  {object}  Error
// @Router       /workspaces/{id}/comments [get]
func (h *ReviewHandler) ListComments(c *gin.Context) {
	workspaceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	comments, err := h.reviewSvc.ListCommentsWithAnchors(c.Request.Context(), workspaceID)
	if err != nil {
		InternalError(c, err)
		return
	}

	c.JSON(http.StatusOK, toAnchoredCommentResponses(comments))
}

type CreateCommentRequest struct {
	Repo       string `json:"repo"`
	FilePath   string `json:"file_path" binding:"required"`
	LineNumber *int   `json:"line_number"`
	Content    string `json:"content" binding:"required"`
	// Side is "old" (a line the diff DELETES) or "new" (default). Old-side is how
	// a reviewer says "you shouldn't have deleted this" — impossible to express
	// while comments could only anchor to new-side line numbers.
	Side string `json:"side"`
	// ContextLines is an optional caller-supplied anchor snapshot (JSON). The old
	// side of a diff isn't in the working tree, so only the client that rendered
	// the diff can snapshot it; new-side comments omit it and the server snapshots.
	ContextLines string `json:"context_lines"`
}

// CreateSessionComment creates a new comment for a workspace.
// @Summary      Create a comment
// @Description  Create a new comment for a workspace
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "Workspace ID"
// @Param        request  body      CreateCommentRequest  true  "Comment details"
// @Success      201     {object}  CommentResponse
// @Failure      400     {object}  Error
// @Failure      500     {object}  Error
// @Router       /workspaces/{id}/comments [post]
func (h *ReviewHandler) CreateSessionComment(c *gin.Context) {
	workspaceID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid workspace ID")
		return
	}

	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		if _, err := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, workspaceID); err != nil {
			writeAuthzError(c, err)
			return
		}
	}

	if err := h.sessionSvc.CheckNotArchived(c.Request.Context(), workspaceID); err != nil {
		if errors.Is(err, service.ErrWorkspaceArchived) {
			RespondErrorWithDetails(c, http.StatusForbidden, "WORKSPACE_ARCHIVED", "归档工作空间不允许此操作", nil)
			return
		}
		InternalError(c, err)
		return
	}

	var req CreateCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	comment, err := h.reviewSvc.CreateSessionComment(c.Request.Context(), workspaceID, service.CreateCommentInput{
		Repo:         req.Repo,
		FilePath:     req.FilePath,
		LineNumber:   req.LineNumber,
		Content:      req.Content,
		Side:         req.Side,
		ContextLines: req.ContextLines,
	})
	if err != nil {
		InternalError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toCommentResponse(comment))
}

// ResolveCommentRequest is the PATCH /comments/:id/resolved body.
type ResolveCommentRequest struct {
	// Resolved is the review verdict. Pointer so an omitted field is rejected
	// rather than silently read as false (un-resolving a comment by accident).
	Resolved *bool  `json:"resolved" binding:"required"`
	By       string `json:"by"`
}

// SetCommentResolved records the review verdict on a line-level comment.
// @Summary      Resolve or reopen a comment
// @Description  Set a comment's review verdict. Independent of send-to-agent, which only records delivery — an injected comment stays unresolved until a reviewer judges it.
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id       path      string                 true  "Comment ID"
// @Param        request  body      ResolveCommentRequest  true  "Verdict"
// @Success      200  {object}  CommentResponse
// @Failure      400  {object}  Error
// @Failure      404  {object}  Error
// @Router       /comments/{id}/resolved [patch]
func (h *ReviewHandler) SetCommentResolved(c *gin.Context) {
	commentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid comment ID")
		return
	}

	wsID, werr := h.reviewSvc.CommentWorkspaceID(c.Request.Context(), commentID)
	if werr != nil {
		NotFound(c, "COMMENT")
		return
	}
	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		if _, aerr := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, wsID); aerr != nil {
			writeAuthzError(c, aerr)
			return
		}
	}

	var req ResolveCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		BadRequest(c, err.Error())
		return
	}

	comment, err := h.reviewSvc.SetCommentResolved(c.Request.Context(), commentID, *req.Resolved, req.By)
	if err != nil {
		// The comment can vanish between the authorization lookup above and this
		// write (concurrent delete, or a workspace cascade). That is a 404, not a
		// server fault — reporting 500 would send the client retrying a request
		// that can never succeed.
		if errors.Is(err, sql.ErrNoRows) {
			NotFound(c, "COMMENT")
			return
		}
		InternalError(c, err)
		return
	}

	c.JSON(http.StatusOK, toCommentResponse(comment))
}

// SendCommentToAgent sends a comment to the agent as feedback.
// @Summary      Send comment to agent
// @Description  Send a comment to the agent as feedback
// @Tags         Review
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "Comment ID"
// @Success      204
// @Failure      400  {object}  Error
// @Failure      500  {object}  Error
// @Router       /comments/{id}/send-to-agent [post]
func (h *ReviewHandler) SendCommentToAgent(c *gin.Context) {
	commentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		BadRequest(c, "invalid comment ID")
		return
	}

	if userID := c.GetInt64("auth_user_id"); userID > 0 && h.Authz != nil {
		wsID, werr := h.reviewSvc.CommentWorkspaceID(c.Request.Context(), commentID)
		if werr != nil {
			NotFound(c, "COMMENT")
			return
		}
		if _, aerr := h.Authz.CanAccessWorkspace(c.Request.Context(), userID, wsID); aerr != nil {
			writeAuthzError(c, aerr)
			return
		}
	}

	if err := h.reviewSvc.SendCommentToAgent(c.Request.Context(), commentID); err != nil {
		RespondError(c, http.StatusBadRequest, "SEND_FAILED", err.Error())
		return
	}

	c.Status(http.StatusNoContent)
}
