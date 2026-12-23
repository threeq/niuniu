package agentproxy

import (
	"context"
	"errors"
)

// ErrModelBudgetExceeded is returned when an owner has used up their monthly
// token allowance. This is a hard stop: no new session or turn may start until
// the budget is raised or the next UTC month begins.
var ErrModelBudgetExceeded = errors.New("model token budget exceeded")

// ErrTerminalTaskAgentDisabled is returned when a chat/agent session is asked
// to start on a workspace linked to a terminal bot task. Terminal tasks are
// manual-shell only and never spawn an agent session.
var ErrTerminalTaskAgentDisabled = errors.New("terminal task does not start an agent session")

// BudgetDecision is the outcome of a budget check. Allowed=false is a hard
// stop; ProjectWarning is advisory only and the request still runs.
type BudgetDecision struct {
	Allowed        bool
	OwnerExceeded  bool
	ProjectWarning bool
	UsedTokens     int64
	LimitTokens    int64
	Period         string
}

// ModelBudgetChecker is the enforcement hook injected into AgentProxy. A nil
// checker means budgets are not configured and every request is allowed.
type ModelBudgetChecker interface {
	Check(ctx context.Context, ownerType string, ownerID, projectID int64) (BudgetDecision, error)
}
