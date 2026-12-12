package perm

import "testing"

func TestPolicyHeadless(t *testing.T) {
	// Strict headless: reads pass, mutations denied.
	p := NewPolicy(false)
	if p.Check("Read", false) != Allow || p.Check("LS", false) != Allow || p.Check("Grep", false) != Allow {
		t.Error("read-only tools must be allowed")
	}
	for _, name := range []string{"Write", "Edit", "Bash", "Computer"} {
		if got := p.Check(name, false); got != Deny {
			t.Errorf("strict headless %s = %v, want Deny", name, got)
		}
	}
	if !IsWrite("Bash") || IsWrite("Read") {
		t.Error("IsWrite classification wrong")
	}

	// Observation-only invocations are reads, even for a mutating tool.
	if got := p.Check("Computer", true); got != Allow {
		t.Errorf("observation-only Computer = %v, want Allow", got)
	}

	// -y: mutations allowed.
	y := NewPolicy(true)
	for _, name := range []string{"Write", "Edit", "Bash", "Computer"} {
		if got := y.Check(name, false); got != Allow {
			t.Errorf("-y %s = %v, want Allow", name, got)
		}
	}
}

func TestIsObservationOnly(t *testing.T) {
	cases := []struct {
		tool  string
		input string
		want  bool
	}{
		{"Computer", `{"action":"windows"}`, true},
		{"Computer", `{"action":"WINDOWS"}`, true},
		{"Computer", `{"action":"screenshot"}`, false},
		{"Computer", `{"action":"click","x":1,"y":2}`, false},
		{"Computer", `{}`, false},
		{"Computer", `not json`, false},
		{"Bash", `{"action":"windows"}`, false},
		{"Unknown", `{"action":"windows"}`, false},
	}
	for _, tc := range cases {
		if got := IsObservationOnly(tc.tool, []byte(tc.input)); got != tc.want {
			t.Errorf("IsObservationOnly(%s, %s) = %v, want %v", tc.tool, tc.input, got, tc.want)
		}
	}
}

func TestAllowAllChecker(t *testing.T) {
	c := AllowAllChecker()
	for _, name := range []string{"Write", "Bash", "LS", "Anything"} {
		if c.Check(name, false) != Allow {
			t.Errorf("AllowAll %s != Allow", name)
		}
	}
}
