package node

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestLoadOrCreateIdentity_PersistsAndProtectsPermissions(t *testing.T) {
	dir := t.TempDir()
	id1, created, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	if !created {
		t.Fatal("expected first call to create identity")
	}
	wantFP := ComputeFingerprint(id1.Identity.EdPub)
	if id1.Fingerprint != wantFP || len(wantFP) != 64 {
		t.Fatalf("fingerprint mismatch: got %q want %q", id1.Fingerprint, wantFP)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(IdentityPath(dir))
		if err != nil {
			t.Fatalf("stat identity: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("identity file perm = %o, want 0600", perm)
		}
		di, err := os.Stat(NodeDir(dir))
		if err != nil {
			t.Fatalf("stat node dir: %v", err)
		}
		if perm := di.Mode().Perm(); perm != 0o700 {
			t.Fatalf("node dir perm = %o, want 0700", perm)
		}
	}

	id2, created, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("reload identity: %v", err)
	}
	if created {
		t.Fatal("expected reload not to create a new identity")
	}
	if id2.Fingerprint != id1.Fingerprint {
		t.Fatalf("fingerprint changed on reload: %q vs %q", id2.Fingerprint, id1.Fingerprint)
	}
	if string(id2.Identity.EdPriv) != string(id1.Identity.EdPriv) {
		t.Fatal("private key changed on reload")
	}

	// Tampering with the stored fingerprint must be rejected.
	raw, err := os.ReadFile(IdentityPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	var file IdentityFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	file.Fingerprint = "deadbeef"
	tampered, _ := json.Marshal(file)
	if err := os.WriteFile(IdentityPath(dir), tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIdentity(dir); !errors.Is(err, ErrIdentityCorrupt) {
		t.Fatalf("expected ErrIdentityCorrupt, got %v", err)
	}
}

func TestCredentials_RoundTripAndPermissions(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadCredentials(dir); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("expected ErrNotPaired, got %v", err)
	}
	creds := Credentials{
		ServerURL:   "http://127.0.0.1:3000",
		NodeID:      42,
		NodeToken:   "nnt_secret_token",
		Fingerprint: "fp",
		PairedAt:    time.Now().UTC().Truncate(time.Second),
	}
	if err := SaveCredentials(dir, creds); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(CredentialsPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("credentials perm = %o, want 0600", perm)
		}
	}
	got, err := LoadCredentials(dir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	if got.NodeID != 42 || got.NodeToken != creds.NodeToken || got.ServerURL != creds.ServerURL {
		t.Fatalf("credentials mismatch: %+v", got)
	}
}

func TestHandshakeSignVerify(t *testing.T) {
	id, err := newTestIdentity()
	if err != nil {
		t.Fatal(err)
	}
	nonce := []byte("0123456789abcdef0123456789abcdef")
	payload := []byte(`{"version":"test","os":"linux"}`)
	ts := time.Now().Unix()
	sig := SignHandshake(id.Identity, "7", id.Fingerprint, nonce, ts, payload)
	if !VerifyHandshake(id.Identity.EdPub, "7", id.Fingerprint, nonce, ts, payload, sig) {
		t.Fatal("valid handshake signature rejected")
	}
	if VerifyHandshake(id.Identity.EdPub, "8", id.Fingerprint, nonce, ts, payload, sig) {
		t.Fatal("node id tamper accepted")
	}
	if VerifyHandshake(id.Identity.EdPub, "7", "other-fp", nonce, ts, payload, sig) {
		t.Fatal("fingerprint tamper accepted")
	}
	if VerifyHandshake(id.Identity.EdPub, "7", id.Fingerprint, []byte("other-nonce"), ts, payload, sig) {
		t.Fatal("nonce tamper accepted")
	}
	if VerifyHandshake(id.Identity.EdPub, "7", id.Fingerprint, nonce, ts+1, payload, sig) {
		t.Fatal("timestamp tamper accepted")
	}
	if VerifyHandshake(id.Identity.EdPub, "7", id.Fingerprint, nonce, ts, []byte(`{"version":"evil"}`), sig) {
		t.Fatal("payload tamper accepted")
	}
	other, _ := newTestIdentity()
	if VerifyHandshake(other.Identity.EdPub, "7", id.Fingerprint, nonce, ts, payload, sig) {
		t.Fatal("wrong public key accepted")
	}
}

func TestFrameSignVerify(t *testing.T) {
	id, err := newTestIdentity()
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(Inventory{BotCount: 1, Bots: []InventoryBot{{ID: 1, Name: "b"}}})
	seq := int64(3)
	ts := time.Now().Unix()
	sigB64 := SignFrame(id.Identity, "9", FrameInventory, seq, ts, payload)
	if _, err := base64.StdEncoding.DecodeString(sigB64); err != nil {
		t.Fatalf("decode sig: %v", err)
	}
	if !VerifyFrame(id.Identity.EdPub, "9", FrameInventory, seq, ts, payload, sigB64) {
		t.Fatal("valid frame signature rejected")
	}
	if VerifyFrame(id.Identity.EdPub, "9", FrameHeartbeat, seq, ts, payload, sigB64) {
		t.Fatal("type tamper accepted")
	}
	if VerifyFrame(id.Identity.EdPub, "9", FrameInventory, seq+1, ts, payload, sigB64) {
		t.Fatal("seq tamper accepted")
	}
	if VerifyFrame(id.Identity.EdPub, "9", FrameInventory, seq, ts+1, payload, sigB64) {
		t.Fatal("ts tamper accepted")
	}
	if VerifyFrame(id.Identity.EdPub, "9", FrameInventory, seq, ts, append(payload, ' '), sigB64) {
		t.Fatal("payload tamper accepted")
	}
	if VerifyFrame(id.Identity.EdPub, "10", FrameInventory, seq, ts, payload, sigB64) {
		t.Fatal("node id tamper accepted")
	}
}

func TestProbeCapabilities_NonBlockingAndPopulated(t *testing.T) {
	caps := ProbeCapabilities("test-version")
	if caps.OS != runtime.GOOS || caps.Arch != runtime.GOARCH || caps.Version != "test-version" {
		t.Fatalf("unexpected platform caps: %+v", caps)
	}
	if caps.CLIs == nil || caps.Toolchains == nil || caps.GPUs == nil {
		t.Fatal("expected non-nil capability slices")
	}
	if len(caps.CLIs) == 0 {
		t.Fatal("expected CLI probe entries")
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatalf("marshal caps: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatal("invalid caps json")
	}
}

func TestParseMemoryAndHelpers(t *testing.T) {
	if got := parseMemoryMB("16 GB"); got != 16*1024 {
		t.Fatalf("parseMemoryMB 16 GB = %d", got)
	}
	if got := parseMemoryMB("8192 MB"); got != 8192 {
		t.Fatalf("parseMemoryMB 8192 MB = %d", got)
	}
	if got := parseMemoryMB("unknown"); got != 0 {
		t.Fatalf("parseMemoryMB unknown = %d", got)
	}
}
