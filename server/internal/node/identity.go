// Package node implements the node-side identity, protocol, capability probing
// and outbound client used by `niuniu-server node`.
package node

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
)

const (
	NodeDirName         = "node"
	IdentityFileName    = "identity.json"
	CredentialsFileName = "credentials.json"
)

var (
	// ErrIdentityCorrupt is returned when the persisted identity cannot be
	// decoded or its stored fingerprint no longer matches its public key.
	ErrIdentityCorrupt = errors.New("node: stored identity is corrupt or fingerprint mismatch")
	// ErrNotPaired is returned when no node credentials exist for this data dir.
	ErrNotPaired = errors.New("node: not paired with a control plane")
)

// IdentityFile is the on-disk shape of node/identity.json. The blob contains
// the full pairingcrypto identity (X25519 + Ed25519); permissions are 0600.
type IdentityFile struct {
	Version     int       `json:"version"`
	Blob        string    `json:"blob"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
}

// StoredIdentity is the loaded local node identity.
type StoredIdentity struct {
	Identity    *pairingcrypto.Identity
	Fingerprint string
	Path        string
}

// Credentials are the pairing result persisted by the node. The token is a
// secret and must never be logged.
type Credentials struct {
	ServerURL   string    `json:"server_url"`
	NodeID      int64     `json:"node_id"`
	NodeToken   string    `json:"node_token"`
	Fingerprint string    `json:"fingerprint"`
	PairedAt    time.Time `json:"paired_at"`
}

// ComputeFingerprint returns the lowercase hex SHA-256 of an Ed25519 public key.
func ComputeFingerprint(edPub []byte) string {
	sum := sha256.Sum256(edPub)
	return hex.EncodeToString(sum[:])
}

// NodeDir returns the node state directory under dataDir.
func NodeDir(dataDir string) string { return filepath.Join(dataDir, NodeDirName) }

// IdentityPath returns the identity file path under dataDir.
func IdentityPath(dataDir string) string { return filepath.Join(NodeDir(dataDir), IdentityFileName) }

// CredentialsPath returns the credentials file path under dataDir.
func CredentialsPath(dataDir string) string {
	return filepath.Join(NodeDir(dataDir), CredentialsFileName)
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("node: create dir %s: %w", dir, err)
	}
	return os.Chmod(dir, 0o700)
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivateDir(dir); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("node: create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Chmod(path, 0o600)
}

// LoadIdentity reads and validates the persisted identity from dataDir.
func LoadIdentity(dataDir string) (*StoredIdentity, error) {
	path := IdentityPath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file IdentityFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIdentityCorrupt, err)
	}
	blob, err := base64.StdEncoding.DecodeString(file.Blob)
	if err != nil {
		return nil, fmt.Errorf("%w: bad base64", ErrIdentityCorrupt)
	}
	id, err := pairingcrypto.UnmarshalIdentity(blob)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIdentityCorrupt, err)
	}
	if len(id.EdPriv) != ed25519.PrivateKeySize || len(id.EdPub) != ed25519.PublicKeySize {
		return nil, ErrIdentityCorrupt
	}
	derivedPub := ed25519.PrivateKey(id.EdPriv).Public().(ed25519.PublicKey)
	if !ed25519.PublicKey(derivedPub).Equal(ed25519.PublicKey(id.EdPub)) {
		return nil, ErrIdentityCorrupt
	}
	fp := ComputeFingerprint(id.EdPub)
	if file.Fingerprint != "" && file.Fingerprint != fp {
		return nil, ErrIdentityCorrupt
	}
	return &StoredIdentity{Identity: id, Fingerprint: fp, Path: path}, nil
}

// LoadOrCreateIdentity loads the node identity or generates and persists a
// fresh Ed25519/X25519 identity under <dataDir>/node/identity.json.
func LoadOrCreateIdentity(dataDir string) (*StoredIdentity, bool, error) {
	stored, err := LoadIdentity(dataDir)
	if err == nil {
		return stored, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	id, err := pairingcrypto.GenerateIdentity()
	if err != nil {
		return nil, false, fmt.Errorf("node: generate identity: %w", err)
	}
	fp := ComputeFingerprint(id.EdPub)
	file := IdentityFile{
		Version:     1,
		Blob:        base64.StdEncoding.EncodeToString(id.MarshalBinary()),
		Fingerprint: fp,
		CreatedAt:   time.Now().UTC(),
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, false, err
	}
	path := IdentityPath(dataDir)
	if err := writePrivateFile(path, data); err != nil {
		return nil, false, err
	}
	return &StoredIdentity{Identity: id, Fingerprint: fp, Path: path}, true, nil
}

// SaveCredentials persists the node credentials with 0600 permissions.
func SaveCredentials(dataDir string, creds Credentials) error {
	data, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(CredentialsPath(dataDir), data)
}

// LoadCredentials reads the persisted node credentials. Returns ErrNotPaired
// when the node has not completed pairing yet.
func LoadCredentials(dataDir string) (*Credentials, error) {
	raw, err := os.ReadFile(CredentialsPath(dataDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotPaired
		}
		return nil, err
	}
	var creds Credentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, fmt.Errorf("node: parse credentials: %w", err)
	}
	if creds.NodeID <= 0 || creds.NodeToken == "" {
		return nil, ErrNotPaired
	}
	return &creds, nil
}
