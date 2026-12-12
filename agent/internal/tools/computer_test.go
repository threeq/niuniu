package tools

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestComputerDef(t *testing.T) {
	def := Computer{}.Def()
	if def.Name != "Computer" {
		t.Fatalf("name = %q", def.Name)
	}
	schema := string(def.InputSchema)
	for _, action := range []string{"windows", "screenshot", "move", "click", "scroll", "type", "key"} {
		if !strings.Contains(schema, `"`+action+`"`) {
			t.Errorf("schema missing action %q", action)
		}
	}
	if !strings.Contains(schema, `"window"`) {
		t.Errorf("schema missing window capture parameter")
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
		{"window zero", `{"action":"screenshot","window":0}`, "non-zero id"},
		{"window and region", `{"action":"screenshot","window":12,"width":10,"height":10}`, "not both"},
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

func TestComputerWindowsAction(t *testing.T) {
	out, err := (Computer{}).Execute(context.Background(), json.RawMessage(`{"action":"windows"}`))
	if runtime.GOOS != "windows" {
		if err == nil || !strings.Contains(err.Error(), "Windows only") {
			t.Fatalf("non-Windows windows action: out=%q err=%v, want Windows-only error", out, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("windows action: %v", err)
	}
	var res windowListResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if !res.UntrustedObservation || res.Note == "" {
		t.Errorf("observation must be marked untrusted: %+v", res)
	}
	if res.Count != len(res.Windows) {
		t.Errorf("count = %d, len(windows) = %d", res.Count, len(res.Windows))
	}
}

func TestComputerIsReadOnly(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{`{"action":"windows"}`, true},
		{`{"action":"WINDOWS"}`, true},
		{`{"action":"screenshot"}`, false},
		{`{"action":"click","x":1,"y":2}`, false},
		{`{}`, false},
		{`not json`, false},
	}
	for _, tc := range cases {
		if got := (Computer{}).IsReadOnly(json.RawMessage(tc.input)); got != tc.want {
			t.Errorf("IsReadOnly(%s) = %v, want %v", tc.input, got, tc.want)
		}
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
