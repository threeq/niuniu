package main

import "testing"

func TestDecodePermissionToolInput(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
		want map[string]any
	}{
		{"object", map[string]any{"tool_input": map[string]any{"command": "ls"}}, map[string]any{"command": "ls"}},
		{"json string", map[string]any{"tool_input": `{"command":"pwd"}`}, map[string]any{"command": "pwd"}},
		{"empty string", map[string]any{"tool_input": "  "}, map[string]any{}},
		{"missing", map[string]any{"tool_name": "bot_project_list"}, map[string]any{}},
		{"nil", map[string]any{"tool_input": nil}, map[string]any{}},
		{"input alias", map[string]any{"input": map[string]any{"query": "x"}}, map[string]any{"query": "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := decodePermissionToolInput(tc.args)
			if !ok {
				t.Fatalf("expected ok")
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %#v want %#v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("key %s: got %#v want %#v", k, got[k], v)
				}
			}
		})
	}
}
