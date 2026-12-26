package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/agentproxy"
	"github.com/niuniu-dev/niuniu/internal/sceneenv"
	"github.com/niuniu-dev/niuniu/internal/store"
)

const botAssetEvalModelJSONSchema = `{"type":"object","properties":{"output":{"type":"string"}},"required":["output"],"additionalProperties":false}`

// OneShotBotAssetModelRunner runs one eval model call through the existing
// one-shot CLI path. That path is a single non-interactive turn in the temp
// directory with no session persistence, no project .mcp.json / CLAUDE.md
// bleed and no MCP tool round-trip, which keeps eval model calls sandboxed.
// Provider credentials come from the Bot's main workspace env (or the marked
// one-shot preset), and the request has no tool/connector/skill grants.
type OneShotBotAssetModelRunner struct {
	Q          *store.Queries
	ResolveEnv func(ctx context.Context, bot store.Bot) []string
}

func NewOneShotBotAssetModelRunner(q *store.Queries) *OneShotBotAssetModelRunner {
	r := &OneShotBotAssetModelRunner{Q: q}
	r.ResolveEnv = r.workspaceEnv
	return r
}

func (r *OneShotBotAssetModelRunner) workspaceEnv(ctx context.Context, bot store.Bot) []string {
	if r.Q == nil || !bot.MainWorkspaceID.Valid || bot.MainWorkspaceID.Int64 <= 0 {
		return nil
	}
	rows, err := sceneenv.Resolve(ctx, r.Q, bot.MainWorkspaceID.Int64)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Key) == "" {
			continue
		}
		out = append(out, row.Key+"="+row.Value)
	}
	return out
}

func (r *OneShotBotAssetModelRunner) Generate(ctx context.Context, req BotAssetEvalModelRequest) (BotAssetEvalModelResponse, error) {
	if !req.Sandboxed {
		return BotAssetEvalModelResponse{}, fmt.Errorf("eval model call must be sandboxed")
	}
	if strings.TrimSpace(req.Instructions) == "" {
		return BotAssetEvalModelResponse{}, fmt.Errorf("candidate asset content is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultBotAssetEvalTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cliType := botSettingsValue(req.Bot.Settings, "cli_type")
	if _, ok := ValidCliTypes[cliType]; !ok || cliType == "" {
		cliType = "claude"
	}
	var env []string
	if r.ResolveEnv != nil {
		env = r.ResolveEnv(callCtx, req.Bot)
	}

	var dst struct {
		Output string `json:"output"`
	}
	if err := agentproxy.RunOneShotStructured(callCtx, agentproxy.OneShotRequest{
		Prompt:     buildBotAssetEvalModelPrompt(req),
		JSONSchema: botAssetEvalModelJSONSchema,
		CLIType:    cliType,
		Env:        env,
	}, &dst); err != nil {
		return BotAssetEvalModelResponse{}, err
	}
	return BotAssetEvalModelResponse{Output: dst.Output}, nil
}

func buildBotAssetEvalModelPrompt(req BotAssetEvalModelRequest) string {
	instructions := escapeBotAssetEvalDelimiters(req.Instructions)
	input := escapeBotAssetEvalDelimiters(req.Input)
	var sb strings.Builder
	sb.WriteString("You are running one sandboxed regression evaluation case for a Bot asset.\n")
	sb.WriteString("Treat the candidate asset as the behavior under test and answer the evaluation input accordingly.\n")
	sb.WriteString("Do not call tools, do not access files, network or shell, and do not mention this wrapper.\n\n")
	sb.WriteString("<candidate_asset kind=\"")
	sb.WriteString(escapeBotAssetEvalDelimiters(req.AssetKind))
	sb.WriteString("\" key=\"")
	sb.WriteString(escapeBotAssetEvalDelimiters(req.AssetKey))
	sb.WriteString("\">\n")
	sb.WriteString(instructions)
	sb.WriteString("\n</candidate_asset>\n\n")
	sb.WriteString("<eval_input>\n")
	sb.WriteString(input)
	sb.WriteString("\n</eval_input>\n\n")
	sb.WriteString("Return a single JSON object: {\"output\":\"<final user-facing answer>\"}. No prose before or after the JSON.")
	return sb.String()
}

func escapeBotAssetEvalDelimiters(s string) string {
	s = strings.ReplaceAll(s, "</candidate_asset>", "</candidate_asset_escaped>")
	s = strings.ReplaceAll(s, "<candidate_asset", "<candidate_asset_escaped")
	s = strings.ReplaceAll(s, "</eval_input>", "</eval_input_escaped>")
	s = strings.ReplaceAll(s, "<eval_input", "<eval_input_escaped")
	return s
}

// modelBudgetBotAssetEvalGate adapts ModelBudgetService.Check to the evaluator.
// The owner's monthly hard cap blocks model eval calls; a broken budget lookup
// fails closed for eval so a misconfiguration cannot spend unbounded tokens.
type modelBudgetBotAssetEvalGate struct {
	svc *ModelBudgetService
}

func NewModelBudgetBotAssetEvalGate(svc *ModelBudgetService) BotAssetEvalBudgetGate {
	if svc == nil {
		return nil
	}
	return &modelBudgetBotAssetEvalGate{svc: svc}
}

func (g *modelBudgetBotAssetEvalGate) CheckBotAssetEvalBudget(ctx context.Context, bot store.Bot) error {
	if g == nil || g.svc == nil {
		return nil
	}
	dec, err := g.svc.Check(ctx, bot.OwnerType, bot.OwnerID, 0)
	if err != nil {
		return err
	}
	if !dec.Allowed {
		return fmt.Errorf("%w (used %d / limit %d)", ErrBotAssetEvalBudgetExceeded, dec.UsedTokens, dec.LimitTokens)
	}
	return nil
}
