//go:build windows

package tools

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/kbinani/screenshot"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	procSetCursorPos = user32.NewProc("SetCursorPos")
	procMouseEvent   = user32.NewProc("mouse_event")
	procKeybdEvent   = user32.NewProc("keybd_event")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procPrintWindow              = user32.NewProc("PrintWindow")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")

	gdi32                      = syscall.NewLazyDLL("gdi32.dll")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procGetDIBits              = gdi32.NewProc("GetDIBits")

	kernel32proc                   = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess                = kernel32proc.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32proc.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = kernel32proc.NewProc("CloseHandle")
)

var (
	// gwlExStyle is GWL_EXSTYLE (-20) as the low 32 bits the API reads.
	gwlExStyle = ^uint32(19)
)

const (
	wsExToolWindow                 = 0x00000080
	processQueryLimitedInformation = 0x1000
	pwRenderFullContent            = 0x00000002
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

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// computerListWindows enumerates visible top-level windows (EnumWindows).
// Tool windows and shell surfaces (desktop/shell) are filtered out; empty-title
// windows are skipped as noise. Read-only: it never activates or mutates them.
func computerListWindows() ([]windowInfo, error) {
	fg, _, _ := procGetForegroundWindow.Call()
	out := make([]windowInfo, 0, 32)

	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		ex, _, _ := procGetWindowLongW.Call(hwnd, uintptr(gwlExStyle))
		if uint32(ex)&wsExToolWindow != 0 {
			return 1
		}
		title := winWindowText(hwnd)
		if title == "" {
			return 1
		}
		class := winWindowClass(hwnd)
		if class == "Progman" || class == "WorkerW" {
			return 1
		}
		var r winRect
		if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return 1
		}
		w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
		if w < 0 {
			w = 0
		}
		if h < 0 {
			h = 0
		}
		pid := winWindowPID(hwnd)
		minimized, _, _ := procIsIconic.Call(hwnd)
		out = append(out, windowInfo{
			WindowID:  uint64(hwnd),
			Title:     title,
			Class:     class,
			PID:       pid,
			Process:   winProcessName(pid),
			Bounds:    windowRect{X: int(r.Left), Y: int(r.Top), Width: w, Height: h},
			Focused:   hwnd == fg,
			Minimized: minimized != 0,
		})
		return 1
	})
	if ret, _, err := procEnumWindows.Call(cb, 0); ret == 0 {
		if errno, ok := err.(syscall.Errno); ok && errno != 0 {
			return nil, fmt.Errorf("EnumWindows: %v", errno)
		}
	}
	return out, nil
}

func winWindowText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 4096 {
		return ""
	}
	buf := make([]uint16, n+1)
	copied, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if copied == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:copied])
}

func winWindowClass(hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func winWindowPID(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func winProcessName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(h, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 {
		return ""
	}
	return filepath.Base(syscall.UTF16ToString(buf[:size]))
}

// computerCaptureWindow captures one window. PrintWindow(PW_RENDERFULLCONTENT)
// works even when the window is partly obscured; windows that refuse it fall
// back to a screen-region grab of their bounds (correct only if unobscured).
func computerCaptureWindow(id uint64) (*image.RGBA, error) {
	hwnd := uintptr(id)
	if ok, _, _ := procIsWindow.Call(hwnd); ok == 0 {
		return nil, fmt.Errorf("no such window (re-run action=windows for current ids)")
	}
	if icon, _, _ := procIsIconic.Call(hwnd); icon != 0 {
		return nil, fmt.Errorf("window is minimized; restore it before capturing")
	}
	var r winRect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return nil, fmt.Errorf("GetWindowRect failed")
	}
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("window has no drawable area")
	}
	if img, err := winPrintWindow(hwnd, w, h); err == nil {
		return img, nil
	}
	clip := image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)).
		Intersect(screenshot.GetDisplayBounds(0))
	if clip.Empty() {
		return nil, fmt.Errorf("window is off-screen")
	}
	img, err := screenshot.CaptureRect(clip)
	if err != nil {
		return nil, fmt.Errorf("capture window region: %w", err)
	}
	return img, nil
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

func winPrintWindow(hwnd uintptr, w, h int) (*image.RGBA, error) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	bmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	old, _, _ := procSelectObject.Call(memDC, bmp)

	ok, _, _ := procPrintWindow.Call(hwnd, memDC, pwRenderFullContent)
	// GetDIBits refuses a bitmap still selected into the DC.
	procSelectObject.Call(memDC, old)
	if ok == 0 {
		procDeleteObject.Call(bmp)
		return nil, fmt.Errorf("PrintWindow refused")
	}

	buf := make([]byte, w*h*4)
	bi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(w),
		Height:   -int32(h), // top-down rows
		Planes:   1,
		BitCount: 32,
	}
	lines, _, _ := procGetDIBits.Call(memDC, bmp, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), 0)
	procDeleteObject.Call(bmp)
	if lines == 0 {
		return nil, fmt.Errorf("GetDIBits failed")
	}

	// GetDIBits returns BGRA; BI_RGB leaves alpha 0, so force it opaque.
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Pix[i*4+0] = buf[i*4+2]
		img.Pix[i*4+1] = buf[i*4+1]
		img.Pix[i*4+2] = buf[i*4+0]
		img.Pix[i*4+3] = 255
	}
	return img, nil
}
