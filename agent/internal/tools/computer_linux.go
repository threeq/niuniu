//go:build linux

package tools

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Linux input control is delegated to xdotool (X11). Wayland sessions have no
// portable synthetic-input API; the command fails with a clear message there.
func computerInputAction(in computerInput) error {
	if _, err := exec.LookPath("xdotool"); err != nil {
		return fmt.Errorf("computer control on Linux requires xdotool (install it) and an X11 display")
	}
	switch in.Action {
	case "move":
		return xdotool("mousemove", "--sync", itoa(in.x()), itoa(in.y()))
	case "click":
		if err := xdotool("mousemove", "--sync", itoa(in.x()), itoa(in.y())); err != nil {
			return err
		}
		args := []string{"click"}
		if in.Double {
			args = append(args, "--repeat", "2", "--delay", "80")
		}
		args = append(args, xdotoolButton(in.Button))
		return xdotool(args...)
	case "scroll":
		button := "4" // up
		steps := in.Amount
		if steps < 0 {
			button = "5"
			steps = -steps
		}
		return xdotool("click", "--repeat", strconv.Itoa(steps), "--delay", "20", button)
	case "type":
		// Args are passed directly (no shell), so arbitrary text is safe.
		return xdotool("type", "--clearmodifiers", "--", in.Text)
	case "key":
		mods, key := keyCombo(in.Key)
		parts := make([]string, 0, len(mods)+1)
		for _, m := range mods {
			switch m {
			case "cmd", "command", "meta", "win":
				parts = append(parts, "super")
			case "option":
				parts = append(parts, "alt")
			case "control":
				parts = append(parts, "ctrl")
			default:
				parts = append(parts, m)
			}
		}
		if key == "" {
			return fmt.Errorf("key combo %q has no key", in.Key)
		}
		parts = append(parts, key)
		return xdotool("key", "--clearmodifiers", strings.Join(parts, "+"))
	}
	return fmt.Errorf("unsupported action %q", in.Action)
}

func xdotool(args ...string) error {
	out, err := exec.Command("xdotool", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("xdotool %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func xdotoolButton(button string) string {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "right":
		return "3"
	case "middle":
		return "2"
	default:
		return "1"
	}
}

func itoa(v int) string { return strconv.Itoa(v) }
