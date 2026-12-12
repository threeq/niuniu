//go:build !windows

package tools

import (
	"fmt"
	"image"
)

// Window enumeration and per-window capture are implemented on Windows first
// (the MVP target). Other platforms fail explicitly rather than silently
// returning an empty list.
func computerListWindows() ([]windowInfo, error) {
	return nil, fmt.Errorf("action \"windows\" is currently supported on Windows only")
}

func computerCaptureWindow(uint64) (*image.RGBA, error) {
	return nil, fmt.Errorf("window capture is currently supported on Windows only")
}
