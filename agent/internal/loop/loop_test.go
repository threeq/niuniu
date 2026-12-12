package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/agent/internal/model"
	"github.com/niuniu-dev/niuniu/agent/internal/perm"
	"github.com/niuniu-dev/niuniu/agent/internal/tools"
)

// windowTool is a stand-in for the Computer observation action: it reports
// every invocation as read-only.
type windowTool struct{ executed int }

func (w *windowTool) Def() model.ToolDef {
	return model.ToolDef{Name: "Computer", Description: "observe", InputSchema: json.RawMessage(`{"type":"object"}`)}
}

func (w *windowTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	w.executed++
	return "windows", nil
}

func (w *windowTool) IsReadOnly(json.RawMessage) bool { return true }

type denyChecker struct{}

func (denyChecker) Check(string, bool) perm.Decision { return perm.Deny }

type recordingChecker struct{ observationOnly []bool }

func (c *recordingChecker) Check(_ string, observationOnly bool) perm.Decision {
	c.observationOnly = append(c.observationOnly, observationOnly)
	return perm.Allow
}

// An explicit Deny is final, even for a read-only invocation.
func TestDenyWinsOverObservationOnly(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "Computer", json.RawMessage(`{"action":"windows"}`)),
		textResp("stopped"),
	}}
	tool := &windowTool{}
	res, err := Run(context.Background(), fm, tools.NewRegistry(tool), "sys", "observe", Options{Perms: denyChecker{}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tool.executed != 0 {
		t.Errorf("denied tool ran %d times", tool.executed)
	}
	tr := fm.reqs[1].Messages[2].Blocks[0]
	if !tr.IsError || tr.Text == "" {
		t.Errorf("tool_result = %+v, want error", tr)
	}
	if res.Text != "stopped" {
		t.Errorf("answer = %q", res.Text)
	}
}

// The checker learns that the invocation is observation-only.
func TestCheckerSeesObservationOnly(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "Computer", json.RawMessage(`{"action":"windows"}`)),
		textResp("done"),
	}}
	checker := &recordingChecker{}
	tool := &windowTool{}
	if _, err := Run(context.Background(), fm, tools.NewRegistry(tool), "sys", "observe", Options{Perms: checker}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(checker.observationOnly) != 1 || !checker.observationOnly[0] {
		t.Errorf("observationOnly flags = %v, want [true]", checker.observationOnly)
	}
	if tool.executed != 1 {
		t.Errorf("tool ran %d times, want 1", tool.executed)
	}
}

// fakeModel replays a scripted sequence of responses.
type fakeModel struct {
	script []*model.Response
	errs   map[int]error // call index → error to return instead of the script
	calls  int
	reqs   []model.Request
}

func (f *fakeModel) Complete(_ context.Context, req model.Request) (*model.Response, error) {
	if f.calls >= len(f.script) {
		return nil, fmt.Errorf("script exhausted")
	}
	f.reqs = append(f.reqs, req)
	idx := f.calls
	f.calls++
	if err, ok := f.errs[idx]; ok {
		return nil, err
	}
	return f.script[idx], nil
}

// stubTool records its invocations.
type stubTool struct {
	executed []json.RawMessage
}

func (s *stubTool) Def() model.ToolDef {
	return model.ToolDef{Name: "Echo", Description: "echoes", InputSchema: json.RawMessage(`{"type":"object"}`)}
}

func (s *stubTool) Execute(_ context.Context, input json.RawMessage) (string, error) {
	s.executed = append(s.executed, input)
	return "echo-out", nil
}

func textResp(s string) *model.Response {
	return &model.Response{Message: model.Message{Role: model.RoleAssistant, Blocks: []model.Block{{Type: model.BlockText, Text: s}}}, StopReason: model.StopEndTurn}
}

func toolUseResp(id, name string, input json.RawMessage) *model.Response {
	return &model.Response{
		Message:    model.Message{Role: model.RoleAssistant, Blocks: []model.Block{{Type: model.BlockToolUse, ID: id, Name: name, Input: input}}},
		StopReason: model.StopToolUse,
	}
}

func TestRunToolThenAnswer(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "Echo", json.RawMessage(`{"x":1}`)),
		textResp("all done"),
	}}
	tool := &stubTool{}
	reg := tools.NewRegistry(tool)

	res, err := Run(context.Background(), fm, reg, "sys", "go look", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "all done" {
		t.Errorf("answer = %q", res.Text)
	}
	if res.Rounds != 2 {
		t.Errorf("rounds = %d, want 2", res.Rounds)
	}
	if fm.calls != 2 {
		t.Errorf("model calls = %d, want 2", fm.calls)
	}
	if len(tool.executed) != 1 || string(tool.executed[0]) != `{"x":1}` {
		t.Errorf("tool executions = %v", tool.executed)
	}
	// Second request must carry the tool_result back to the model.
	if len(fm.reqs[1].Messages) != 3 {
		t.Fatalf("second request has %d messages, want 3", len(fm.reqs[1].Messages))
	}
	tr := fm.reqs[1].Messages[2]
	if tr.Role != model.RoleUser || tr.Blocks[0].Type != model.BlockToolResult ||
		tr.Blocks[0].ToolUseID != "tu_1" || tr.Blocks[0].Text != "echo-out" || tr.Blocks[0].IsError {
		t.Errorf("tool_result message = %+v", tr)
	}
}

func TestRunUnknownToolRecovers(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "NoSuchTool", nil),
		textResp("recovered"),
	}}
	reg := tools.NewRegistry(&stubTool{})

	answer, err := Run(context.Background(), fm, reg, "", "go", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if answer.Text != "recovered" {
		t.Errorf("answer = %q", answer.Text)
	}
	tr := fm.reqs[1].Messages[2].Blocks[0]
	if !tr.IsError || !strings.Contains(tr.Text, "unknown tool") {
		t.Errorf("error tool_result = %+v", tr)
	}
}

func TestRunBudgetExhausted(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "Echo", nil),
		toolUseResp("tu_2", "Echo", nil),
	}}
	reg := tools.NewRegistry(&stubTool{})

	_, err := Run(context.Background(), fm, reg, "", "go", Options{MaxTurns: 2})
	if err == nil || !strings.Contains(err.Error(), "turn budget exhausted") {
		t.Fatalf("err = %v, want budget exhaustion", err)
	}
}

func TestRunAggregatesUsage(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		{Message: model.Message{Role: model.RoleAssistant, Blocks: []model.Block{
			{Type: model.BlockToolUse, ID: "tu_1", Name: "Echo", Input: json.RawMessage(`{}`)}}},
			StopReason: model.StopToolUse,
			Usage:      model.Usage{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 50, CacheCreationTokens: 5}},
		{Message: model.Message{Role: model.RoleAssistant, Blocks: []model.Block{
			{Type: model.BlockText, Text: "all done"}}},
			StopReason: model.StopEndTurn,
			Usage:      model.Usage{InputTokens: 200, OutputTokens: 20, CacheReadTokens: 120}},
	}}
	reg := tools.NewRegistry(&stubTool{})

	res, err := Run(context.Background(), fm, reg, "", "go", Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := model.Usage{InputTokens: 300, OutputTokens: 30, CacheReadTokens: 170, CacheCreationTokens: 5}
	if res.Usage != want {
		t.Errorf("usage = %+v, want %+v", res.Usage, want)
	}
	if res.Rounds != 2 {
		t.Errorf("rounds = %d, want 2", res.Rounds)
	}
}

func TestSessionTranscript(t *testing.T) {
	fm := &fakeModel{script: []*model.Response{
		toolUseResp("tu_1", "Echo", json.RawMessage(`{"x":1}`)),
		textResp("done"),
	}}
	reg := tools.NewRegistry(&stubTool{})
	sess := NewSession(fm, reg, "sys")
	if _, err := sess.Prompt(context.Background(), "first question", Options{}); err != nil {
		t.Fatal(err)
	}
	tr := sess.Transcript()
	for _, want := range []string{"USER: first question", "ASSISTANT: done", "TOOL Echo"} {
		if !strings.Contains(tr, want) {
			t.Errorf("transcript missing %q:\n%s", want, tr)
		}
	}
	// 新会话 transcript 只含自己的历史。
	sess2 := NewSession(fm, reg, "sys")
	if strings.Contains(sess2.Transcript(), "first question") {
		t.Error("fresh session transcript must be empty of other sessions")
	}
}

func TestThinkingEventsAndConfigPassthrough(t *testing.T) {
	thinkResp := &model.Response{
		Message: model.Message{Role: model.RoleAssistant, Blocks: []model.Block{
			{Type: model.BlockThinking, Text: "let me check the dir", Signature: "sig"},
			{Type: model.BlockToolUse, ID: "tu_1", Name: "Echo", Input: json.RawMessage(`{}`)}},
		},
		StopReason: model.StopToolUse,
	}
	fm := &fakeModel{script: []*model.Response{
		thinkResp,
		{Message: model.Message{Role: model.RoleAssistant, Blocks: []model.Block{
			{Type: model.BlockText, Text: "done"}}}, StopReason: model.StopEndTurn},
	}}
	reg := tools.NewRegistry(&stubTool{})
	sess := NewSession(fm, reg, "sys")

	var kinds []EventKind
	res, err := sess.Prompt(context.Background(), "go", Options{
		Thinking: model.ThinkingConfig{BudgetTokens: 4096},
		OnEvent:  func(e Event) { kinds = append(kinds, e.Kind) },
	})
	if err != nil {
		t.Fatal(err)
	}
	// 事件序：thinking → tool start/end → text。
	want := []EventKind{EventThinking, EventToolStart, EventToolEnd, EventText}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Errorf("event[%d] = %v, want %v", i, kinds[i], want[i])
		}
	}
	// Thinking 配置透传给每一轮请求。
	for i, req := range fm.reqs {
		if req.Thinking.BudgetTokens != 4096 {
			t.Errorf("round %d thinking = %+v, want budget 4096", i+1, req.Thinking)
		}
	}
	// 思考块按序保留在 assistant 历史中（回传给模型）。
	hist := fm.reqs[1].Messages[1].Blocks
	if len(hist) != 2 || hist[0].Type != model.BlockThinking || hist[0].Signature != "sig" {
		t.Errorf("history thinking block = %+v", hist)
	}
	// thinking 不进最终文本。
	if res.Text != "done" {
		t.Errorf("final = %q", res.Text)
	}
}
