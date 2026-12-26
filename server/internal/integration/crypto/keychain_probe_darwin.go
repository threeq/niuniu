//go:build darwin

package crypto

import (
	"fmt"
	"os/exec"
	"strings"
)

// probeKeychainUsable reports whether macOS has a default keychain. Without
// one, `security find-generic-password` prints "could not be found" for every
// item — indistinguishable to go-keyring from a truly absent key — and
// `security add-generic-password` pops a blocking SecurityAgent dialog.
func probeKeychainUsable() error {
	out, err := exec.Command("/usr/bin/security", "default-keychain").CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("no default keychain: %s", msg)
		}
		return fmt.Errorf("no default keychain: %w", err)
	}
	return nil
}
