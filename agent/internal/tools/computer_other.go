//go:build !windows && !linux && !darwin

package tools

import "fmt"

func computerInputAction(in computerInput) error {
	return fmt.Errorf("computer control is not supported on this platform")
}
