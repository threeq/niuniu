package store

import (
	"context"
	"database/sql"
	"time"
)

// Node is a distributed worker node registered with the control plane.
// TokenHash stores only the SHA-256 hex digest of the node bearer token; the
// plaintext token is never persisted or logged.
type Node struct {
	ID            int64        `json:"id"`
	OwnerType     string       `json:"owner_type"`
	OwnerID       int64        `json:"owner_id"`
	Name          string       `json:"name"`
	Kind          string       `json:"kind"`
	Status        string       `json:"status"`
	PublicKey     string       `json:"public_key"`
	Fingerprint   string       `json:"fingerprint"`
	Version       string       `json:"version"`
	Os            string       `json:"os"`
	Arch          string       `json:"arch"`
	Capabilities  string       `json:"capabilities"`
	Inventory     string       `json:"inventory"`
	PairedAt      sql.NullTime `json:"paired_at"`
	LastSeen      sql.NullTime `json:"last_seen"`
	RevokedAt     sql.NullTime `json:"revoked_at"`
	TokenHash     string       `json:"-"`
	TokenIssuedAt sql.NullTime `json:"token_issued_at"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

const nodeColumns = `id, owner_type, owner_id, name, kind, status, public_key, fingerprint,
	version, os, arch, capabilities, inventory, paired_at, last_seen, revoked_at,
	token_hash, token_issued_at, created_at, updated_at`

func scanNode(row rowScanner) (Node, error) {
	var n Node
	err := row.Scan(
		&n.ID, &n.OwnerType, &n.OwnerID, &n.Name, &n.Kind, &n.Status,
		&n.PublicKey, &n.Fingerprint, &n.Version, &n.Os, &n.Arch,
		&n.Capabilities, &n.Inventory, &n.PairedAt, &n.LastSeen, &n.RevokedAt,
		&n.TokenHash, &n.TokenIssuedAt, &n.CreatedAt, &n.UpdatedAt,
	)
	return n, err
}

type CreateNodeParams struct {
	OwnerType    string
	OwnerID      int64
	Name         string
	Kind         string
	Status       string
	PublicKey    string
	Fingerprint  string
	Version      string
	Os           string
	Arch         string
	Capabilities string
}

func (q *Queries) CreateNode(ctx context.Context, arg CreateNodeParams) (Node, error) {
	now := time.Now().UTC()
	var id int64
	err := q.db.QueryRowContext(ctx, `INSERT INTO nodes
		(owner_type, owner_id, name, kind, status, public_key, fingerprint, version, os, arch, capabilities, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		arg.OwnerType, arg.OwnerID, arg.Name, arg.Kind, arg.Status, arg.PublicKey,
		arg.Fingerprint, arg.Version, arg.Os, arg.Arch, arg.Capabilities, now, now).Scan(&id)
	if err != nil {
		return Node{}, err
	}
	return q.GetNode(ctx, id)
}

func (q *Queries) GetNode(ctx context.Context, id int64) (Node, error) {
	return scanNode(q.db.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE id = ?`, id))
}

func (q *Queries) GetNodeByFingerprint(ctx context.Context, fingerprint string) (Node, error) {
	return scanNode(q.db.QueryRowContext(ctx,
		`SELECT `+nodeColumns+` FROM nodes WHERE fingerprint = ? ORDER BY id DESC LIMIT 1`, fingerprint))
}

type ListNodesByOwnerParams struct {
	OwnerType      string
	OwnerID        int64
	IncludeRemoved bool
}

func (q *Queries) ListNodesByOwner(ctx context.Context, arg ListNodesByOwnerParams) ([]Node, error) {
	query := `SELECT ` + nodeColumns + ` FROM nodes WHERE owner_type = ? AND owner_id = ?`
	if !arg.IncludeRemoved {
		query += ` AND status <> 'removed'`
	}
	query += ` ORDER BY id DESC`
	rows, err := q.db.QueryContext(ctx, query, arg.OwnerType, arg.OwnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

type ResetNodeForPairingParams struct {
	ID           int64
	Name         string
	PublicKey    string
	Fingerprint  string
	Version      string
	Os           string
	Arch         string
	Capabilities string
}

// ResetNodeForPairing reuses an unpaired/removed node row for a new pairing
// attempt with the same identity fingerprint, clearing any previous owner,
// token and pairing state.
func (q *Queries) ResetNodeForPairing(ctx context.Context, arg ResetNodeForPairingParams) (Node, error) {
	now := time.Now().UTC()
	_, err := q.db.ExecContext(ctx, `UPDATE nodes SET
		owner_type = 'user', owner_id = 0, name = ?, kind = 'paired', status = 'pending',
		public_key = ?, fingerprint = ?, version = ?, os = ?, arch = ?, capabilities = ?,
		inventory = '{}', paired_at = NULL, last_seen = NULL, revoked_at = NULL,
		token_hash = '', token_issued_at = NULL, updated_at = ?
		WHERE id = ?`,
		arg.Name, arg.PublicKey, arg.Fingerprint, arg.Version, arg.Os, arg.Arch,
		arg.Capabilities, now, arg.ID)
	if err != nil {
		return Node{}, err
	}
	return q.GetNode(ctx, arg.ID)
}

func (q *Queries) ClaimNodeOwner(ctx context.Context, id int64, ownerType string, ownerID int64, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE nodes SET owner_type = ?, owner_id = ?, updated_at = ? WHERE id = ? AND status = 'pending'`,
		ownerType, ownerID, now, id)
	return err
}

func (q *Queries) CompleteNodePairing(ctx context.Context, id int64, tokenHash string, now time.Time) (Node, error) {
	_, err := q.db.ExecContext(ctx, `UPDATE nodes SET
		status = 'offline', paired_at = ?, token_hash = ?, token_issued_at = ?,
		revoked_at = NULL, updated_at = ?
		WHERE id = ? AND status <> 'removed'`,
		now, tokenHash, now, now, id)
	if err != nil {
		return Node{}, err
	}
	return q.GetNode(ctx, id)
}

func (q *Queries) UpdateNodeOnline(ctx context.Context, id int64, version, osName, arch, capabilities string, now time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE nodes SET
		status = 'online', version = ?, os = ?, arch = ?, capabilities = ?,
		last_seen = ?, updated_at = ?
		WHERE id = ? AND status <> 'removed'`,
		version, osName, arch, capabilities, now, now, id)
	return err
}

func (q *Queries) UpdateNodeOffline(ctx context.Context, id int64, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE nodes SET status = 'offline', updated_at = ? WHERE id = ? AND status = 'online'`,
		now, id)
	return err
}

func (q *Queries) TouchNodeLastSeen(ctx context.Context, id int64, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE nodes SET last_seen = ?, updated_at = ? WHERE id = ? AND status <> 'removed'`,
		now, now, id)
	return err
}

func (q *Queries) SaveNodeInventory(ctx context.Context, id int64, inventory string, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE nodes SET inventory = ?, last_seen = ?, updated_at = ? WHERE id = ? AND status <> 'removed'`,
		inventory, now, now, id)
	return err
}

func (q *Queries) RevokeNode(ctx context.Context, id int64, now time.Time) (Node, error) {
	_, err := q.db.ExecContext(ctx, `UPDATE nodes SET
		status = 'removed', revoked_at = ?, token_hash = '', updated_at = ?
		WHERE id = ? AND status <> 'removed'`,
		now, now, id)
	if err != nil {
		return Node{}, err
	}
	return q.GetNode(ctx, id)
}

// NodePairingSession is a short-lived, one-time pairing session created by a
// node. Both the 6-digit pairing code and the node-held pair secret are stored
// only as SHA-256 hex digests.
type NodePairingSession struct {
	ID             string        `json:"id"`
	NodeID         int64         `json:"node_id"`
	CodeHash       string        `json:"-"`
	PairSecretHash string        `json:"-"`
	Status         string        `json:"status"`
	Attempts       int64         `json:"attempts"`
	MaxAttempts    int64         `json:"max_attempts"`
	ClaimedBy      sql.NullInt64 `json:"claimed_by"`
	ClaimedAt      sql.NullTime  `json:"claimed_at"`
	ConfirmedAt    sql.NullTime  `json:"confirmed_at"`
	ExpiresAt      time.Time     `json:"expires_at"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

const nodePairingColumns = `id, node_id, code_hash, pair_secret_hash, status, attempts,
	max_attempts, claimed_by, claimed_at, confirmed_at, expires_at, created_at, updated_at`

func scanNodePairingSession(row rowScanner) (NodePairingSession, error) {
	var p NodePairingSession
	err := row.Scan(
		&p.ID, &p.NodeID, &p.CodeHash, &p.PairSecretHash, &p.Status, &p.Attempts,
		&p.MaxAttempts, &p.ClaimedBy, &p.ClaimedAt, &p.ConfirmedAt, &p.ExpiresAt,
		&p.CreatedAt, &p.UpdatedAt,
	)
	return p, err
}

type CreateNodePairingSessionParams struct {
	ID             string
	NodeID         int64
	CodeHash       string
	PairSecretHash string
	MaxAttempts    int64
	ExpiresAt      time.Time
}

func (q *Queries) CreateNodePairingSession(ctx context.Context, arg CreateNodePairingSessionParams) (NodePairingSession, error) {
	now := time.Now().UTC()
	_, err := q.db.ExecContext(ctx, `INSERT INTO node_pairing_sessions
		(id, node_id, code_hash, pair_secret_hash, status, attempts, max_attempts,
		 claimed_by, claimed_at, confirmed_at, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'pending', 0, ?, NULL, NULL, NULL, ?, ?, ?)`,
		arg.ID, arg.NodeID, arg.CodeHash, arg.PairSecretHash, arg.MaxAttempts,
		arg.ExpiresAt, now, now)
	if err != nil {
		return NodePairingSession{}, err
	}
	return q.GetNodePairingSession(ctx, arg.ID)
}

func (q *Queries) GetNodePairingSession(ctx context.Context, id string) (NodePairingSession, error) {
	return scanNodePairingSession(q.db.QueryRowContext(ctx,
		`SELECT `+nodePairingColumns+` FROM node_pairing_sessions WHERE id = ?`, id))
}

func (q *Queries) FindNodePairingSessionsByCodeHash(ctx context.Context, codeHash string) ([]NodePairingSession, error) {
	rows, err := q.db.QueryContext(ctx,
		`SELECT `+nodePairingColumns+` FROM node_pairing_sessions WHERE code_hash = ? ORDER BY created_at DESC LIMIT 10`,
		codeHash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NodePairingSession{}
	for rows.Next() {
		p, err := scanNodePairingSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (q *Queries) IncrementNodePairingAttempts(ctx context.Context, id string, now time.Time) (int64, error) {
	if _, err := q.db.ExecContext(ctx,
		`UPDATE node_pairing_sessions SET attempts = attempts + 1, updated_at = ? WHERE id = ?`,
		now, id); err != nil {
		return 0, err
	}
	var attempts int64
	err := q.db.QueryRowContext(ctx,
		`SELECT attempts FROM node_pairing_sessions WHERE id = ?`, id).Scan(&attempts)
	return attempts, err
}

func (q *Queries) ClaimNodePairingSession(ctx context.Context, id string, userID int64, now time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE node_pairing_sessions
		SET status = 'claimed', claimed_by = ?, claimed_at = ?, updated_at = ?
		WHERE id = ? AND status = 'pending'`,
		userID, now, now, id)
	return err
}

func (q *Queries) ConfirmNodePairingSession(ctx context.Context, id string, now time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE node_pairing_sessions
		SET status = 'confirmed', confirmed_at = ?, updated_at = ?
		WHERE id = ? AND status = 'claimed'`,
		now, now, id)
	return err
}

func (q *Queries) SetNodePairingStatus(ctx context.Context, id, status string, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE node_pairing_sessions SET status = ?, updated_at = ? WHERE id = ?`,
		status, now, id)
	return err
}

func (q *Queries) CancelNodePairingSessionsForNode(ctx context.Context, nodeID int64, now time.Time) error {
	_, err := q.db.ExecContext(ctx,
		`UPDATE node_pairing_sessions SET status = 'cancelled', updated_at = ?
		 WHERE node_id = ? AND status IN ('pending','claimed')`,
		now, nodeID)
	return err
}

func (q *Queries) DeleteNodePairingSessionsForNode(ctx context.Context, nodeID int64) error {
	_, err := q.db.ExecContext(ctx,
		`DELETE FROM node_pairing_sessions WHERE node_id = ?`, nodeID)
	return err
}
