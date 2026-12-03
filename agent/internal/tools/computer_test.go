package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestComputerDef(t *testing.T) {
	def := Computer{}.Def()
	if def.Name != "Computer" {
		t.Fatalf("name = %q", def.Name)
	}
	schema := string(def.InputSchema)
	for _, action := range []string{"screenshot", "move", "click", "scroll", "type", "key"} {
		if !strings.Contains(schema, `"`+action+`"`) {
			t.Errorf("schema missing action %q", action)
		}
	}
	// Screenshot output is fixed under .niuniu/computer; model-supplied paths
	// would allow arbitrary file overwrite.
	if strings.Contains(schema, `"path"`) {
		t.Errorf("schema must not accept a path override")
	}
}

func TestComputerValidation(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"missing action", `{}`, "action is required"},
		{"unknown action", `{"action":"explode"}`, "unknown action"},
		{"click without coords", `{"action":"click"}`, "requires both x and y"},
		{"negative coords", `{"action":"move","x":-1,"y":0}`, "non-negative"},
		{"bad button", `{"action":"click","x":1,"y":2,"button":"elbow"}`, "button must be"},
		{"scroll zero", `{"action":"scroll"}`, "scroll requires a non-zero amount"},
		{"type empty", `{"action":"type"}`, "type requires text"},
		{"key empty", `{"action":"key"}`, "key requires a key combo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := (Computer{}).Execute(context.Background(), json.RawMessage(tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestKeyComboParsing(t *testing.T) {
	mods, key := keyCombo("Ctrl+Shift+S")
	if key != "s" {
		t.Fatalf("key = %q, want s", key)
	}
	if strings.Join(mods, ",") != "ctrl,shift" {
		t.Fatalf("mods = %v", mods)
	}
}
