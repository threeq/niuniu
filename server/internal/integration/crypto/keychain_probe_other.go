//go:build !darwin

package crypto

// probeKeychainUsable is a no-op outside macOS: the other go-keyring backends
// already report an unavailable backend as a non-ErrNotFound error.
func probeKeychainUsable() error { return nil }
