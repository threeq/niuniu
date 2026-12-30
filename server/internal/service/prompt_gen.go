package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// PromptGenService calls the Claude API to generate and optimize prompts.
type PromptGenService struct {
	apiKey string
	model  string
}

// NewPromptGenService creates a new PromptGenService.
// If apiKey is empty, methods will return an error at call time.
func NewPromptGenService(apiKey string) *PromptGenService {
	model := "claude-sonnet-4-20250514"
	return &PromptGenService{apiKey: apiKey, model: model}
}

// GenerateResult is the response from GeneratePrompt.
type GenerateResult struct {
	Prompt      string `json:"prompt"`
	Explanation string `json:"explanation"`
}

// OptimizeResult is the response from OptimizePrompt.
type OptimizeResult struct {
	Prompt  string   `json:"prompt"`
	Changes []string `json:"changes"`
}

// GeneratePrompt asks Claude to generate an agent role's system prompt.
func (s *PromptGenService) GeneratePrompt(ctx context.Context, name, description, projectContext string) (GenerateResult, error) {
	if s.apiKey == "" {
		return GenerateResult{}, errors.New("API key not configured")
	}

	systemPrompt := `You are an expert at writing system prompts for AI agent roles.
Given a role name, description, and project context, generate a high-quality system prompt that the agent should use.

You MUST respond with valid JSON only, no markdown fences, in this exact format:
{"prompt": "<the generated system prompt>", "explanation": "<brief explanation of design choices>"}`

	userMessage := fmt.Sprintf("Role name: %s\nDescription: %s\nProject context: %s", name, description, projectContext)

	raw, err := s.callClaude(ctx, systemPrompt, userMessage, 0) // 0 = default 4096
	if err != nil {
		return GenerateResult{}, fmt.Errorf("claude API call failed: %w", err)
	}

	var result GenerateResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return GenerateResult{}, fmt.Errorf("failed to parse claude response: %w", err)
	}
	return result, nil
}

// OptimizePrompt asks Claude to improve an existing prompt based on feedback.
func (s *PromptGenService) OptimizePrompt(ctx context.Context, currentPrompt, feedback string) (OptimizeResult, error) {
	if s.apiKey == "" {
		return OptimizeResult{}, errors.New("API key not configured")
	}

	systemPrompt := `You are an expert at optimizing system prompts for AI agents.
Given a current prompt and user feedback, produce an improved version.

You MUST respond with valid JSON only, no markdown fences, in this exact format:
{"prompt": "<the optimized prompt>", "changes": ["<change 1>", "<change 2>"]}`

	userMessage := fmt.Sprintf("Current prompt:\n%s\n\nFeedback:\n%s", currentPrompt, feedback)

	raw, err := s.callClaude(ctx, systemPrompt, userMessage, 0) // 0 = default 4096
	if err != nil {
		return OptimizeResult{}, fmt.Errorf("claude API call failed: %w", err)
	}

	var result OptimizeResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return OptimizeResult{}, fmt.Errorf("failed to parse claude response: %w", err)
	}
	return result, nil
}

// claudeResponse is the Anthropic Messages API response structure.
type claudeResponse struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// callClaude makes a single request to the Anthropic Messages API.
// maxTokens defaults to 4096 when 0 is passed.
func (s *PromptGenService) callClaude(ctx context.Context, systemPrompt, userMessage string, maxTokens int) (string, error) {
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	reqBody := map[string]interface{}{
		"model":      s.model,
		"max_tokens": maxTokens,
		"system":     systemPrompt,
		"messages": []map[string]string{
			{"role": "user", "content": userMessage},
		},
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", s.apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("claude API returned status %d: %s", resp.StatusCode, string(respBody))
	}

	var cr claudeResponse
	if err := json.Unmarshal(respBody, &cr); err != nil {
		return "", fmt.Errorf("unmarshal response: %w", err)
	}

	if cr.Error != nil {
		return "", fmt.Errorf("claude API error: %s: %s", cr.Error.Type, cr.Error.Message)
	}

	for _, block := range cr.Content {
		if block.Type == "text" {
			return block.Text, nil
		}
	}

	return "", errors.New("no text content in claude response")
}
