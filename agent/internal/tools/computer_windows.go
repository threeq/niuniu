//go:build windows

package tools

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	procSetCursorPos = user32.NewProc("SetCursorPos")
	procMouseEvent   = user32.NewProc("mouse_event")
	procKeybdEvent   = user32.NewProc("keybd_event")
)

const (
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	keyEventUp      = 0x0002

	vkShift   = 0x10
	vkControl = 0x11
	vkAlt     = 0x12
	vkWin     = 0x5B
)

func computerInputAction(in computerInput) error {
	switch in.Action {
	case "move":
		return winSetCursor(in.x(), in.y())
	case "click":
		if err := winSetCursor(in.x(), in.y()); err != nil {
			return err
		}
		down, up := winButtonFlags(in.Button)
		clicks := 1
		if in.Double {
			clicks = 2
		}
		for i := 0; i < clicks; i++ {
			procMouseEvent.Call(down, 0, 0, 0, 0)
			time.Sleep(20 * time.Millisecond)
			procMouseEvent.Call(up, 0, 0, 0, 0)
			if i+1 < clicks {
				time.Sleep(80 * time.Millisecond)
			}
		}
		return nil
	case "scroll":
		// Win32 wheel delta: 120 per notch; positive = away from the user (up).
		delta := int32(in.Amount * 120)
		procMouseEvent.Call(mouseWheel, 0, 0, uintptr(delta), 0)
		return nil
	case "type":
		return winTypeText(in.Text)
	case "key":
		mods, key := keyCombo(in.Key)
		vk, ok := winVK(key)
		if !ok {
			return fmt.Errorf("unsupported key %q", key)
		}
		for _, m := range mods {
			if mv, ok := winModifierVK(m); ok {
				procKeybdEvent.Call(uintptr(mv), 0, 0, 0)
			}
		}
		procKeybdEvent.Call(uintptr(vk), 0, 0, 0)
		time.Sleep(15 * time.Millisecond)
		procKeybdEvent.Call(uintptr(vk), 0, keyEventUp, 0)
		for i := len(mods) - 1; i >= 0; i-- {
			if mv, ok := winModifierVK(mods[i]); ok {
				procKeybdEvent.Call(uintptr(mv), 0, keyEventUp, 0)
			}
		}
		return nil
	}
	return fmt.Errorf("unsupported action %q", in.Action)
}

func winSetCursor(x, y int) error {
	ok, _, err := procSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y)))
	if ok == 0 {
		return fmt.Errorf("SetCursorPos(%d,%d) failed: %v", x, y, err)
	}
	return nil
}

func winButtonFlags(button string) (down, up uintptr) {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "right":
		return mouseRightDown, mouseRightUp
	case "middle":
		return mouseMiddleDown, mouseMiddleUp
	default:
		return mouseLeftDown, mouseLeftUp
	}
}

func winModifierVK(mod string) (int, bool) {
	switch mod {
	case "ctrl", "control":
		return vkControl, true
	case "shift":
		return vkShift, true
	case "alt", "option":
		return vkAlt, true
	case "cmd", "command", "meta", "win", "super":
		return vkWin, true
	}
	return 0, false
}

func winVK(key string) (int, bool) {
	if len(key) == 1 {
		c := key[0]
		switch {
		case c >= 'a' && c <= 'z':
			return int(c - 'a' + 'A'), true
		case c >= '0' && c <= '9':
			return int(c), true
		}
		switch c {
		case '-':
			return 0xBD, true
		case '=':
			return 0xBB, true
		case '[':
			return 0xDB, true
		case ']':
			return 0xDD, true
		case '\\':
			return 0xDC, true
		case ';':
			return 0xBA, true
		case '\'':
			return 0xDE, true
		case ',':
			return 0xBC, true
		case '.':
			return 0xBE, true
		case '/':
			return 0xBF, true
		case '`':
			return 0xC0, true
		}
	}
	named := map[string]int{
		"enter": 0x0D, "return": 0x0D, "tab": 0x09, "esc": 0x1B, "escape": 0x1B,
		"space": 0x20, "backspace": 0x08, "delete": 0x2E, "insert": 0x2D,
		"home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
		"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	}
	if vk, ok := named[key]; ok {
		return vk, true
	}
	if strings.HasPrefix(key, "f") {
		var n int
		if _, err := fmt.Sscanf(key, "f%d", &n); err == nil && n >= 1 && n <= 12 {
			return 0x70 + n - 1, true
		}
	}
	return 0, false
}

// winTypeText puts the text on the clipboard and sends Ctrl+V: Win32's
// per-key events cannot express arbitrary Unicode, and this preserves emoji /
// CJK input exactly.
func winTypeText(text string) error {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	script := "[Console]::OutputEncoding=[Text.Encoding]::UTF8; " +
		"$t=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + b64 + "')); " +
		"Set-Clipboard -Value $t"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("set clipboard for typing failed: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	time.Sleep(30 * time.Millisecond)
	procKeybdEvent.Call(vkControl, 0, 0, 0)
	procKeybdEvent.Call('V', 0, 0, 0)
	time.Sleep(15 * time.Millisecond)
	procKeybdEvent.Call('V', 0, keyEventUp, 0)
	procKeybdEvent.Call(vkControl, 0, keyEventUp, 0)
	return nil
}
