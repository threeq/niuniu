//go:build darwin

package tools

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// macOS input control uses cliclick when installed (best mouse support) and
// System Events via osascript for typing/keys. Both need Accessibility
// permission for the process running the agent.
func computerInputAction(in computerInput) error {
	if in.Action == "type" {
		return macType(in.Text)
	}
	if in.Action == "key" {
		return macKey(in.Key)
	}
	if _, err := exec.LookPath("cliclick"); err != nil {
		// Fallback: System Events can click at a point but cannot scroll or
		// double-click reliably.
		switch in.Action {
		case "move":
			return fmt.Errorf("computer control on macOS needs cliclick for mouse actions (brew install cliclick)")
		case "click":
			return osascript(fmt.Sprintf(`tell application "System Events" to click at {%d, %d}`, in.x(), in.y()))
		case "scroll":
			return osascript(fmt.Sprintf(`tell application "System Events" to key code %d`, macScrollKeyCode(in.Amount)))
		}
		return fmt.Errorf("unsupported action %q", in.Action)
	}
	switch in.Action {
	case "move":
		return cliclick(fmt.Sprintf("m:%d,%d", in.x(), in.y()))
	case "click":
		verb := "c"
		switch strings.ToLower(strings.TrimSpace(in.Button)) {
		case "right":
			verb = "rc"
		case "middle":
			return fmt.Errorf("macOS cliclick has no middle-click; use left or right")
		}
		if in.Double {
			verb = "dc"
			if in.Button == "right" {
				verb = "rc" // no double right-click primitive; two calls below
			}
		}
		cmd := fmt.Sprintf("%s:%d,%d", verb, in.x(), in.y())
		if verb == "rc" && in.Double {
			if err := cliclick(cmd); err != nil {
				return err
			}
			return cliclick(cmd)
		}
		return cliclick(cmd)
	case "scroll":
		// cliclick has no wheel primitive for a delta; page up/down is the
		// closest portable approximation via System Events.
		return osascript(fmt.Sprintf(`tell application "System Events" to key code %d`, macScrollKeyCode(in.Amount)))
	}
	return fmt.Errorf("unsupported action %q", in.Action)
}

func macScrollKeyCode(amount int) int {
	if amount > 0 {
		return 116 // page up
	}
	return 121 // page down
}

func cliclick(cmd string) error {
	out, err := exec.Command("cliclick", cmd).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cliclick %s: %v: %s", cmd, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func macType(text string) error {
	escaped := strings.ReplaceAll(text, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return osascript(fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped))
}

func macKey(combo string) error {
	mods, key := keyCombo(combo)
	if key == "" {
		return fmt.Errorf("key combo %q has no key", combo)
	}
	using := make([]string, 0, len(mods))
	for _, m := range mods {
		switch m {
		case "ctrl", "control":
			using = append(using, "control down")
		case "shift":
			using = append(using, "shift down")
		case "alt", "option":
			using = append(using, "option down")
		case "cmd", "command", "meta", "win", "super":
			using = append(using, "command down")
		}
	}
	suffix := ""
	if len(using) > 0 {
		suffix = " using {" + strings.Join(using, ", ") + "}"
	}
	if code, ok := macKeyCode(key); ok {
		return osascript(fmt.Sprintf(`tell application "System Events" to key code %d%s`, code, suffix))
	}
	if len([]rune(key)) == 1 {
		return osascript(fmt.Sprintf(`tell application "System Events" to keystroke "%s"%s`, key, suffix))
	}
	return fmt.Errorf("unsupported key %q", key)
}

func macKeyCode(key string) (int, bool) {
	codes := map[string]int{
		"enter": 36, "return": 36, "tab": 48, "esc": 53, "escape": 53, "space": 49,
		"backspace": 51, "delete": 117, "home": 115, "end": 119,
		"pageup": 116, "pagedown": 121, "up": 126, "down": 125, "left": 123, "right": 124,
		"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97,
		"f7": 98, "f8": 100, "f9": 101, "f10": 109, "f11": 103, "f12": 111,
	}
	code, ok := codes[key]
	return code, ok
}

func osascript(script string) error {
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("osascript failed (grant Accessibility permission to the agent): %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func itoa(v int) string { return strconv.Itoa(v) }
