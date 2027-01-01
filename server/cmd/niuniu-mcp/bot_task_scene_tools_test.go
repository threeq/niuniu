package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBotTaskSceneTools_SceneListAndCreateParams(t *testing.T) {
	s, fake := newBotTaskToolsTestServer(t)
	if s.GetTool("bot_scene_list") == nil {
		t.Fatalf("bot_scene_list tool is not registered")
	}
	createTool := s.GetTool("bot_task_create")
	if createTool == nil {
		t.Fatalf("bot_task_create tool is not registered")
	}
	desc := createTool.Tool.Description
	for _, want := range []string{"scene_ids", "auto_scene_selection", "bot_scene_list"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("bot_task_create description should mention %q: %s", want, desc)
		}
	}

	last := func() mgmtRecordedCall {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.calls) == 0 {
			t.Fatalf("no API call recorded")
		}
		return fake.calls[len(fake.calls)-1]
	}

	// bot_scene_list hits the read-only scenes endpoint.
	res := callBotTaskTool(t, s, "bot_scene_list", map[string]any{})
	if res.IsError {
		t.Fatalf("bot_scene_list returned error: %+v", res.Content)
	}
	got := last()
	if got.Method != http.MethodGet || got.Path != "/mcp/sessions/42/bot/scenes" {
		t.Fatalf("scene list forwarded to %s %s", got.Method, got.Path)
	}

	// bot_task_create forwards explicit scene_ids and auto_scene_selection.
	res = callBotTaskTool(t, s, "bot_task_create", map[string]any{
		"title":                "场景任务",
		"scene_ids":            []any{float64(5), float64(8)},
		"auto_scene_selection": false,
	})
	if res.IsError {
		t.Fatalf("bot_task_create error: %+v", res.Content)
	}
	got = last()
	if got.Method != http.MethodPost || got.Path != "/mcp/sessions/42/bot/tasks" {
		t.Fatalf("create forwarded to %s %s", got.Method, got.Path)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	ids := numberListArg(body["scene_ids"])
	if len(ids) != 2 || ids[0] != 5 || ids[1] != 8 {
		t.Fatalf("scene_ids not forwarded: %+v", body)
	}
	if v, ok := body["auto_scene_selection"].(bool); !ok || v {
		t.Fatalf("auto_scene_selection not forwarded: %+v", body)
	}

	// Omitting scene options leaves the server default (auto selection on).
	res = callBotTaskTool(t, s, "bot_task_create", map[string]any{"title": "默认场景任务"})
	if res.IsError {
		t.Fatalf("bot_task_create default error: %+v", res.Content)
	}
	got = last()
	body = map[string]any{}
	if err := json.Unmarshal([]byte(got.Body), &body); err != nil {
		t.Fatalf("decode default create body: %v", err)
	}
	if _, ok := body["scene_ids"]; ok {
		t.Fatalf("scene_ids should be omitted by default: %+v", body)
	}
	if _, ok := body["auto_scene_selection"]; ok {
		t.Fatalf("auto_scene_selection should be omitted by default: %+v", body)
	}
}
