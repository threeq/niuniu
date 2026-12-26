//go:build darwin

package crypto

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestKeychainUnavailableWithTempHome: a fresh HOME has no login keychain, so
// /usr/bin/security reports the key as missing. The store must surface an
// unavailable-backend error instead of ErrKeyNotFound, and Set must refuse
// before invoking `security add-generic-password` (which pops a GUI dialog).
func TestKeychainUnavailableWithTempHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	store := NewKeychainStore()
	if _, err := store.Get(); err == nil || errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("Get err = %v, want keychain-unavailable error (not ErrKeyNotFound)", err)
	}
	if err := store.Set(mustKey(t, 9)); err == nil {
		t.Fatal("Set must fail when no login keychain is reachable")
	}
}

// TestLoadIntegrationKeyringTempHomeNoLegacyFileIsFatal: with no keychain and
// no legacy key file, startup must fail loudly rather than mint a new key or
// leave a plaintext file behind.
func TestLoadIntegrationKeyringTempHomeNoLegacyFileIsFatal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvBackend, "")
	dir := t.TempDir()

	if _, err := LoadIntegrationKeyring(dir); err == nil {
		t.Fatal("expected unavailable-keychain error")
	}
	if _, err := os.Stat(filepath.Join(dir, "integration_secret")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("must not create a plaintext key file, stat err = %v", err)
	}
}

// TestLoadIntegrationKeyringTempHomeDegradesWithLegacyFile: an existing legacy
// key file is reused when the keychain is unusable, preserving the key value.
func TestLoadIntegrationKeyringTempHomeDegradesWithLegacyFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvBackend, "")
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "integration_secret")
	want := mustKey(t, 31)
	writeLegacyFile(t, legacyPath, want)

	out, err := LoadIntegrationKeyring(dir)
	if err != nil {
		t.Fatalf("LoadIntegrationKeyring: %v", err)
	}
	if out.Backend != BackendFile || !out.Degraded {
		t.Fatalf("want degraded file backend, got backend=%q degraded=%v", out.Backend, out.Degraded)
	}
	if !bytes.Equal(out.Keyring.current, want) {
		t.Fatal("degraded fallback must reuse the existing file key")
	}
}
