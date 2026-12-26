package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// Bot memory upkeep LLM interface. Upkeep is a server-side, tool-less pass:
// the model only receives a read-only list of eligible memories and returns
// structured maintenance suggestions (summaries, semantic merges, conflict
// resolutions, low-value pointers). The service enforces all safety rules
// (core/user protection, scope isolation, secret filtering) before applying
// anything, and falls back to deterministic maintenance when the model is
// unavailable or returns an unusable answer.

var (
	ErrBotMemoryLLMNotConfigured = errors.New("bot memory upkeep LLM is not configured")
	ErrBotMemoryLLMInvalidOutput = errors.New("bot memory upkeep LLM returned invalid output")
)

const (
	defaultBotMemoryLLMModel    = "claude-haiku-4-5-20251001"
	defaultBotMemoryLLMEndpoint = "https://api.anthropic.com/v1/messages"
	anthropicMessagesVersion    = "2023-06-01"
	defaultBotMemoryLLMMaxTok   = 2048
)

type BotMemoryUpkeepLLMMemory struct {
	ID         int64   `json:"id"`
	Scope      string  `json:"scope"`
	ScopeID    int64   `json:"scope_id"`
	Kind       string  `json:"kind"`
	Content    string  `json:"content"`
	Confidence float64 `json:"confidence"`
	SourceType string  `json:"source_type"`
}

type BotMemoryUpkeepLLMRequest struct {
	BotID    int64                      `json:"bot_id"`
	Memories []BotMemoryUpkeepLLMMemory `json:"memories"`
}

type BotMemoryUpkeepSummarySuggestion struct {
	MemberIDs  []int64  `json:"member_ids"`
	Content    string   `json:"content"`
	Kind       string   `json:"kind,omitempty"`
	Confidence *float64 `json:"confidence,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

type BotMemoryUpkeepMergeSuggestion struct {
	MemberIDs  []int64  `json:"member_ids"`
	KeeperID   int64    `json:"keeper_id,omitempty"`
	Content    string   `json:"content"`
	Confidence *float64 `json:"confidence,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

type BotMemoryUpkeepConflictSuggestion struct {
	MemberIDs  []int64  `json:"member_ids"`
	WinnerID   int64    `json:"winner_id"`
	Content    string   `json:"content,omitempty"`
	Confidence *float64 `json:"confidence,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// BotMemoryUpkeepLLMResponse is the strict JSON shape the model returns.
type BotMemoryUpkeepLLMResponse struct {
	Summary     string                              `json:"summary"`
	Summaries   []BotMemoryUpkeepSummarySuggestion  `json:"summaries"`
	Merges      []BotMemoryUpkeepMergeSuggestion    `json:"merges"`
	Conflicts   []BotMemoryUpkeepConflictSuggestion `json:"conflicts"`
	LowValueIDs []int64                             `json:"low_value_ids"`
}

// BotMemoryUpkeepLLM is the pluggable summarization / semantic-analysis hook.
type BotMemoryUpkeepLLM interface {
	AnalyzeBotMemories(ctx context.Context, req BotMemoryUpkeepLLMRequest) (BotMemoryUpkeepLLMResponse, error)
}

const botMemoryUpkeepSystemPrompt = `You are a careful memory maintenance assistant for a personal AI bot.
You receive a JSON list of active long-term memories. Propose ONLY the following maintenance actions:
1. summaries: compress one or more related memories (same scope + scope_id) into one concise summary that preserves every important fact, decision, preference or constraint.
2. merges: merge semantically duplicate memories (same scope + scope_id) into one memory.
3. conflicts: when two or more memories in the same scope contradict each other, pick the winner_id that should stay active and explain why.
4. low_value_ids: list ids of memories that are clearly low-value, stale or obsolete.

Hard rules:
- Never reference or change memories outside the provided list.
- Never mix different scopes in one proposal.
- Preserve the original language of the memory content.
- Never include secrets, tokens, passwords or credential values.
- Prefer keeping the strongest/most specific facts; do not invent facts that are not present.
- Use empty arrays when there is nothing to do.

Return ONLY a single JSON object with this exact shape:
{
  "summary": "<=200 char overall memory index summary",
  "summaries": [{"member_ids": [1,2], "content": "concise summary", "kind": "summary", "confidence": 0.7, "reason": "..."}],
  "merges": [{"member_ids": [3,4], "keeper_id": 3, "content": "merged content", "confidence": 0.8, "reason": "..."}],
  "conflicts": [{"member_ids": [5,6], "winner_id": 5, "content": "resolved content (optional)", "confidence": 0.8, "reason": "..."}],
  "low_value_ids": [7]
}
No prose before or after the JSON. No code fences.`

// AnthropicBotMemoryUpkeepLLM calls the Anthropic Messages API directly. The
// API key defaults to ANTHROPIC_API_KEY when not injected explicitly.
type AnthropicBotMemoryUpkeepLLM struct {
	APIKey     string
	Model      string
	Endpoint   string
	HTTPClient *http.Client
}

func NewAnthropicBotMemoryUpkeepLLM(apiKey, model, endpoint string) *AnthropicBotMemoryUpkeepLLM {
	if model == "" {
		model = strings.TrimSpace(os.Getenv("NIUNIU_BOT_MEMORY_LLM_MODEL"))
	}
	if model == "" {
		model = defaultBotMemoryLLMModel
	}
	if endpoint == "" {
		endpoint = strings.TrimSpace(os.Getenv("NIUNIU_BOT_MEMORY_LLM_ENDPOINT"))
	}
	if endpoint == "" {
		if base := strings.TrimRight(strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")), "/"); base != "" {
			endpoint = base + "/v1/messages"
		}
	}
	if endpoint == "" {
		endpoint = defaultBotMemoryLLMEndpoint
	}
	return &AnthropicBotMemoryUpkeepLLM{
		APIKey:     apiKey,
		Model:      model,
		Endpoint:   endpoint,
		HTTPClient: &http.Client{},
	}
}

type anthropicMemoryLLMRequest struct {
	Model     string                      `json:"model"`
	MaxTokens int                         `json:"max_tokens"`
	System    string                      `json:"system"`
	Messages  []anthropicMemoryLLMMessage `json:"messages"`
}

type anthropicMemoryLLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicMemoryLLMResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (c *AnthropicBotMemoryUpkeepLLM) AnalyzeBotMemories(ctx context.Context, req BotMemoryUpkeepLLMRequest) (BotMemoryUpkeepLLMResponse, error) {
	apiKey := strings.TrimSpace(c.APIKey)
	if apiKey == "" {
		apiKey = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
	}
	if apiKey == "" {
		// A custom endpoint (local proxy / test stub) may accept keyless
		// requests; the official Anthropic endpoint never does.
		if c.Endpoint == "" || c.Endpoint == defaultBotMemoryLLMEndpoint {
			return BotMemoryUpkeepLLMResponse{}, ErrBotMemoryLLMNotConfigured
		}
	}
	if len(req.Memories) == 0 {
		return BotMemoryUpkeepLLMResponse{}, nil
	}
	memoriesJSON, err := json.Marshal(req.Memories)
	if err != nil {
		return BotMemoryUpkeepLLMResponse{}, err
	}
	body := anthropicMemoryLLMRequest{
		Model:     c.Model,
		MaxTokens: defaultBotMemoryLLMMaxTok,
		System:    botMemoryUpkeepSystemPrompt,
		Messages: []anthropicMemoryLLMMessage{{
			Role:    "user",
			Content: "Maintain these memories and return the JSON object:\n\n" + string(memoriesJSON),
		}},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return BotMemoryUpkeepLLMResponse{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(raw))
	if err != nil {
		return BotMemoryUpkeepLLMResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", apiKey)
	httpReq.Header.Set("anthropic-version", anthropicMessagesVersion)

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return BotMemoryUpkeepLLMResponse{}, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return BotMemoryUpkeepLLMResponse{}, fmt.Errorf("anthropic returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var parsed anthropicMemoryLLMResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return BotMemoryUpkeepLLMResponse{}, fmt.Errorf("%w: %v", ErrBotMemoryLLMInvalidOutput, err)
	}
	if parsed.Error != nil {
		return BotMemoryUpkeepLLMResponse{}, fmt.Errorf("anthropic error: %s", parsed.Error.Message)
	}
	var text string
	for _, block := range parsed.Content {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			text = block.Text
			break
		}
	}
	if strings.TrimSpace(text) == "" {
		return BotMemoryUpkeepLLMResponse{}, fmt.Errorf("%w: empty content", ErrBotMemoryLLMInvalidOutput)
	}
	return parseBotMemoryUpkeepLLMResponse(text)
}

// parseBotMemoryUpkeepLLMResponse accepts bare JSON, fenced JSON, or JSON
// wrapped in stray prose. Any non-JSON / malformed payload is an error so the
// caller can fall back to deterministic upkeep.
func parseBotMemoryUpkeepLLMResponse(s string) (BotMemoryUpkeepLLMResponse, error) {
	candidates := []string{strings.TrimSpace(s)}
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		rest = strings.TrimPrefix(rest, "json")
		rest = strings.TrimPrefix(rest, "JSON")
		if j := strings.Index(rest, "```"); j >= 0 {
			candidates = append(candidates, strings.TrimSpace(rest[:j]))
		}
	}
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			candidates = append(candidates, strings.TrimSpace(s[i:j+1]))
		}
	}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		var out BotMemoryUpkeepLLMResponse
		if err := json.Unmarshal([]byte(cand), &out); err == nil {
			return out, nil
		}
	}
	return BotMemoryUpkeepLLMResponse{}, fmt.Errorf("%w: could not parse JSON", ErrBotMemoryLLMInvalidOutput)
}
