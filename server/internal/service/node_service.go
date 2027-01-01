package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/store"
)

var (
	ErrNodeNotFound            = errors.New("node not found")
	ErrNodeForbidden           = errors.New("node forbidden")
	ErrNodeUnauthorized        = errors.New("node unauthorized or revoked")
	ErrNodeRemoved             = errors.New("node removed")
	ErrNodeFingerprintConflict = errors.New("node fingerprint already paired; remove the node first")
	ErrInvalidNodeIdentity     = errors.New("invalid node identity")
	ErrInvalidInventory        = errors.New("invalid node inventory")

	ErrPairingNotFound        = errors.New("pairing session not found")
	ErrPairingInvalidCode     = errors.New("invalid pairing code")
	ErrPairingSecretInvalid   = errors.New("invalid pairing secret")
	ErrPairingExpired         = errors.New("pairing session expired")
	ErrPairingAlreadyUsed     = errors.New("pairing session already used")
	ErrPairingNotClaimed      = errors.New("pairing session not claimed")
	ErrPairingClaimedByOther  = errors.New("pairing session claimed by another caller")
	ErrPairingForbidden       = errors.New("pairing session does not belong to caller")
	ErrPairingTooManyAttempts = errors.New("too many pairing attempts")
	ErrPairingRateLimited     = errors.New("pairing rate limited")
	ErrPairingCancelled       = errors.New("pairing session cancelled")
)

const (
	defaultPairingTTL         = 10 * time.Minute
	defaultPairingMaxAttempts = 5
	defaultNodeCreateLimit    = 20
	defaultNodeClaimLimit     = 30
	defaultNodeRateWindow     = time.Minute
	defaultPendingTokenTTL    = 10 * time.Minute
)

type nodeConnHandle struct {
	id      uint64
	closeFn func()
	sendFn  func([]byte) error
}

type pendingNodeToken struct {
	nodeID    int64
	token     string
	expiresAt time.Time
}

// NodeService owns distributed node registration, pairing, revocation and the
// live outbound connection registry. It enforces owner isolation and never
// stores plaintext node tokens (only SHA-256 hex digests).
type NodeService struct {
	q  *store.Queries
	db *store.DB

	cfgMu       sync.RWMutex
	nowFn       func() time.Time
	pairingTTL  time.Duration
	maxAttempts int64
	rateWindow  time.Duration
	createLimit int
	claimLimit  int

	mu            sync.Mutex
	conns         map[int64]*nodeConnHandle
	connSeq       uint64
	pendingTokens map[string]pendingNodeToken

	limitMu    sync.Mutex
	createHits map[string][]time.Time
	claimHits  map[string][]time.Time

	hookMu         sync.RWMutex
	frameHandler   func(nodeID int64, typ string, payload json.RawMessage)
	connectHook    func(ctx context.Context, nodeID int64)
	disconnectHook func(ctx context.Context, nodeID int64)
	removeHook     func(ctx context.Context, node *store.Node)
}

// NewNodeService builds a NodeService. db may be nil in pure-store tests, in
// which case confirmation updates are not transactional.
func NewNodeService(q *store.Queries, db *store.DB) *NodeService {
	return &NodeService{
		q:             q,
		db:            db,
		nowFn:         func() time.Time { return time.Now().UTC() },
		pairingTTL:    defaultPairingTTL,
		maxAttempts:   defaultPairingMaxAttempts,
		rateWindow:    defaultNodeRateWindow,
		createLimit:   defaultNodeCreateLimit,
		claimLimit:    defaultNodeClaimLimit,
		conns:         make(map[int64]*nodeConnHandle),
		pendingTokens: make(map[string]pendingNodeToken),
		createHits:    make(map[string][]time.Time),
		claimHits:     make(map[string][]time.Time),
	}
}

// SetClock overrides the service clock (tests).
func (s *NodeService) SetClock(fn func() time.Time) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if fn == nil {
		fn = func() time.Time { return time.Now().UTC() }
	}
	s.nowFn = fn
}

// SetPairingTTL overrides the pairing session TTL (tests).
func (s *NodeService) SetPairingTTL(d time.Duration) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if d > 0 {
		s.pairingTTL = d
	}
}

// SetMaxPairingAttempts overrides the per-session attempt limit (tests).
func (s *NodeService) SetMaxPairingAttempts(n int64) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if n > 0 {
		s.maxAttempts = n
	}
}

// SetRateLimits overrides the creation/claim rate limits per window (tests).
// A non-positive value disables that limiter.
func (s *NodeService) SetRateLimits(createLimit, claimLimit int, window time.Duration) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.createLimit = createLimit
	s.claimLimit = claimLimit
	if window > 0 {
		s.rateWindow = window
	}
}

func (s *NodeService) now() time.Time {
	s.cfgMu.RLock()
	fn := s.nowFn
	s.cfgMu.RUnlock()
	return fn()
}

func (s *NodeService) ttl() time.Duration {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.pairingTTL
}

func (s *NodeService) attemptLimit() int64 {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.maxAttempts
}

func (s *NodeService) allowRequest(hits map[string][]time.Time, key string, limitFn func() (int, time.Duration)) bool {
	limit, window := limitFn()
	if limit <= 0 {
		return true
	}
	now := s.now()
	cutoff := now.Add(-window)
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	existing := hits[key]
	kept := existing[:0]
	for _, t := range existing {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		hits[key] = kept
		return false
	}
	hits[key] = append(kept, now)
	return true
}

func (s *NodeService) createLimits() (int, time.Duration) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.createLimit, s.rateWindow
}

func (s *NodeService) claimLimits() (int, time.Duration) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.claimLimit, s.rateWindow
}

func hashNodeToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func hashPairingCode(code string) string {
	sum := sha256.Sum256([]byte("niuniu-node-pair-code:v1:" + code))
	return hex.EncodeToString(sum[:])
}

func hashPairSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomSixDigitCode() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	n := binary.BigEndian.Uint32(b[:]) % 1000000
	return fmt.Sprintf("%06d", n), nil
}

func isValidPairingCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// CreatePairingSessionInput is supplied by the node when it starts pairing.
type CreatePairingSessionInput struct {
	PublicKey    string
	Fingerprint  string
	Name         string
	OS           string
	Arch         string
	Version      string
	Capabilities json.RawMessage
	ClientKey    string
}

// PairingSessionCreated is returned to the node that created the session. The
// pairing code is short-lived and single-use; pair secret is node-only.
type PairingSessionCreated struct {
	PairingID  string    `json:"pairing_id"`
	Code       string    `json:"code"`
	ExpiresAt  time.Time `json:"expires_at"`
	TTLSeconds int       `json:"ttl_seconds"`
	PairSecret string    `json:"pair_secret"`
	NodeID     int64     `json:"node_id"`
}

// CreatePairingSession validates the node identity, registers a pending node
// row (or reuses an unpaired/removed row for the same fingerprint) and creates
// a one-time 6-digit pairing session.
func (s *NodeService) CreatePairingSession(ctx context.Context, in CreatePairingSessionInput) (*PairingSessionCreated, error) {
	clientKey := strings.TrimSpace(in.ClientKey)
	if clientKey == "" {
		clientKey = "unknown"
	}
	if !s.allowRequest(s.createHits, clientKey, s.createLimits) {
		return nil, ErrPairingRateLimited
	}

	pubRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PublicKey))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return nil, ErrInvalidNodeIdentity
	}
	fingerprint := node.ComputeFingerprint(pubRaw)
	if fp := strings.TrimSpace(in.Fingerprint); fp != "" && fp != fingerprint {
		return nil, ErrInvalidNodeIdentity
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "node"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	osName := strings.TrimSpace(in.OS)
	arch := strings.TrimSpace(in.Arch)
	version := strings.TrimSpace(in.Version)
	caps := strings.TrimSpace(string(in.Capabilities))
	if caps == "" || caps == "null" {
		caps = "{}"
	}
	if !json.Valid([]byte(caps)) || len(caps) > 64*1024 {
		return nil, ErrInvalidNodeIdentity
	}

	now := s.now()
	var nodeID int64
	existing, err := s.q.GetNodeByFingerprint(ctx, fingerprint)
	switch {
	case err == nil:
		switch existing.Status {
		case "pending", "removed":
			if err := s.q.CancelNodePairingSessionsForNode(ctx, existing.ID, now); err != nil {
				return nil, err
			}
			if existing.Status == "removed" {
				if err := s.q.DeleteNodePairingSessionsForNode(ctx, existing.ID); err != nil {
					return nil, err
				}
			}
			if _, err := s.q.ResetNodeForPairing(ctx, store.ResetNodeForPairingParams{
				ID:           existing.ID,
				Name:         name,
				PublicKey:    base64.StdEncoding.EncodeToString(pubRaw),
				Fingerprint:  fingerprint,
				Version:      version,
				Os:           osName,
				Arch:         arch,
				Capabilities: caps,
			}); err != nil {
				return nil, err
			}
			nodeID = existing.ID
		default:
			return nil, ErrNodeFingerprintConflict
		}
	case errors.Is(err, sql.ErrNoRows):
		created, err := s.q.CreateNode(ctx, store.CreateNodeParams{
			OwnerType:    "user",
			OwnerID:      0,
			Name:         name,
			Kind:         "paired",
			Status:       "pending",
			PublicKey:    base64.StdEncoding.EncodeToString(pubRaw),
			Fingerprint:  fingerprint,
			Version:      version,
			Os:           osName,
			Arch:         arch,
			Capabilities: caps,
		})
		if err != nil {
			return nil, fmt.Errorf("create pending node: %w", err)
		}
		nodeID = created.ID
	default:
		return nil, err
	}

	var code string
	for attempt := 0; attempt < 25; attempt++ {
		c, err := randomSixDigitCode()
		if err != nil {
			return nil, err
		}
		hash := hashPairingCode(c)
		existingSessions, err := s.q.FindNodePairingSessionsByCodeHash(ctx, hash)
		if err != nil {
			return nil, err
		}
		collision := false
		for _, sess := range existingSessions {
			if (sess.Status == "pending" || sess.Status == "claimed") && sess.ExpiresAt.After(now) {
				collision = true
				break
			}
		}
		if !collision {
			code = c
			break
		}
	}
	if code == "" {
		return nil, errors.New("failed to allocate unique pairing code")
	}

	pairingID, err := randomURLToken(18)
	if err != nil {
		return nil, err
	}
	pairSecret, err := randomURLToken(32)
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(s.ttl())
	if _, err := s.q.CreateNodePairingSession(ctx, store.CreateNodePairingSessionParams{
		ID:             pairingID,
		NodeID:         nodeID,
		CodeHash:       hashPairingCode(code),
		PairSecretHash: hashPairSecret(pairSecret),
		MaxAttempts:    s.attemptLimit(),
		ExpiresAt:      expiresAt,
	}); err != nil {
		return nil, err
	}
	return &PairingSessionCreated{
		PairingID:  pairingID,
		Code:       code,
		ExpiresAt:  expiresAt,
		TTLSeconds: int(s.ttl().Seconds()),
		PairSecret: pairSecret,
		NodeID:     nodeID,
	}, nil
}

// PollPairingResult is the node-facing pairing session state.
type PollPairingResult struct {
	PairingID string    `json:"id"`
	Status    string    `json:"status"`
	NodeID    int64     `json:"node_id"`
	ExpiresAt time.Time `json:"expires_at"`
	NodeToken string    `json:"node_token,omitempty"`
}

// PollPairingSession lets the node check pairing progress with its pair secret
// and retrieve the node token exactly once after confirmation.
func (s *NodeService) PollPairingSession(ctx context.Context, pairingID, pairSecret string) (*PollPairingResult, error) {
	session, err := s.q.GetNodePairingSession(ctx, pairingID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPairingNotFound
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(hashPairSecret(pairSecret)), []byte(session.PairSecretHash)) != 1 {
		return nil, ErrPairingSecretInvalid
	}
	now := s.now()
	if session.ExpiresAt.Before(now) && (session.Status == "pending" || session.Status == "claimed") {
		_ = s.q.SetNodePairingStatus(ctx, session.ID, "expired", now)
		session.Status = "expired"
	}
	switch session.Status {
	case "expired":
		return nil, ErrPairingExpired
	case "cancelled":
		return nil, ErrPairingCancelled
	}
	res := &PollPairingResult{
		PairingID: session.ID,
		Status:    session.Status,
		NodeID:    session.NodeID,
		ExpiresAt: session.ExpiresAt,
	}
	if session.Status == "confirmed" {
		s.mu.Lock()
		if pt, ok := s.pendingTokens[session.ID]; ok {
			delete(s.pendingTokens, session.ID)
			s.mu.Unlock()
			if pt.expiresAt.After(now) {
				res.NodeToken = pt.token
			}
		} else {
			s.mu.Unlock()
		}
	}
	return res, nil
}

// ClaimPairingInput claims a node-created pairing code for an owner.
type ClaimPairingInput struct {
	PairingID string
	Code      string
	Owner     OwnerRef
	UserID    int64
	ClientKey string
}

func (s *NodeService) claimRateKey(owner OwnerRef, clientKey string) string {
	key := fmt.Sprintf("%s:%d", owner.Type, owner.ID)
	if k := strings.TrimSpace(clientKey); k != "" {
		key += "|" + k
	}
	return key
}

// findSessionByCode resolves a 6-digit code to the most relevant session.
func (s *NodeService) findSessionByCode(ctx context.Context, code string, now time.Time, preferUserID int64, forConfirm bool) (*store.NodePairingSession, error) {
	hash := hashPairingCode(code)
	sessions, err := s.q.FindNodePairingSessionsByCodeHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, ErrPairingNotFound
	}
	var active *store.NodePairingSession
	var confirmed *store.NodePairingSession
	var claimedByOther *store.NodePairingSession
	var expired *store.NodePairingSession
	for i := range sessions {
		sess := sessions[i]
		if sess.ExpiresAt.Before(now) && (sess.Status == "pending" || sess.Status == "claimed") {
			_ = s.q.SetNodePairingStatus(ctx, sess.ID, "expired", now)
			sess.Status = "expired"
		}
		switch sess.Status {
		case "pending":
			if !forConfirm {
				active = &sessions[i]
			} else if active == nil {
				active = &sessions[i]
			}
		case "claimed":
			if sess.ClaimedBy.Valid && sess.ClaimedBy.Int64 == preferUserID {
				active = &sessions[i]
			} else if claimedByOther == nil {
				claimedByOther = &sessions[i]
			}
		case "confirmed":
			confirmed = &sessions[i]
		case "expired":
			expired = &sessions[i]
		}
	}
	if active != nil {
		// Copy status decisions made in-memory above.
		if active.ExpiresAt.Before(now) && active.Status != "expired" {
			_ = s.q.SetNodePairingStatus(ctx, active.ID, "expired", now)
			active.Status = "expired"
		}
		return active, nil
	}
	if confirmed != nil {
		return confirmed, nil
	}
	if claimedByOther != nil {
		return claimedByOther, nil
	}
	if expired != nil {
		return expired, nil
	}
	return &sessions[0], nil
}

func (s *NodeService) verifyOrConsumeCode(ctx context.Context, session *store.NodePairingSession, code string) error {
	if code == "" {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(hashPairingCode(code)), []byte(session.CodeHash)) == 1 {
		return nil
	}
	attempts, err := s.q.IncrementNodePairingAttempts(ctx, session.ID, s.now())
	if err != nil {
		return err
	}
	limit := session.MaxAttempts
	if limit <= 0 {
		limit = s.attemptLimit()
	}
	if attempts >= limit {
		return ErrPairingTooManyAttempts
	}
	return ErrPairingInvalidCode
}

func (s *NodeService) checkSessionUsable(ctx context.Context, session *store.NodePairingSession, now time.Time) error {
	if session.Attempts >= session.MaxAttempts && session.MaxAttempts > 0 {
		return ErrPairingTooManyAttempts
	}
	if session.ExpiresAt.Before(now) && (session.Status == "pending" || session.Status == "claimed") {
		_ = s.q.SetNodePairingStatus(ctx, session.ID, "expired", now)
		return ErrPairingExpired
	}
	switch session.Status {
	case "expired":
		return ErrPairingExpired
	case "cancelled":
		return ErrPairingCancelled
	case "confirmed":
		return ErrPairingAlreadyUsed
	}
	return nil
}

// ClaimPairingSession is the control-plane claim step: it validates the
// short-lived code and binds the pending node to the caller's owner.
func (s *NodeService) ClaimPairingSession(ctx context.Context, in ClaimPairingInput) (*store.Node, *store.NodePairingSession, error) {
	now := s.now()
	code := strings.TrimSpace(in.Code)
	if !s.allowRequest(s.claimHits, s.claimRateKey(in.Owner, in.ClientKey), s.claimLimits) {
		return nil, nil, ErrPairingRateLimited
	}

	var session store.NodePairingSession
	var err error
	if strings.TrimSpace(in.PairingID) != "" {
		if !isValidPairingCode(code) {
			return nil, nil, ErrPairingInvalidCode
		}
		session, err = s.q.GetNodePairingSession(ctx, strings.TrimSpace(in.PairingID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, ErrPairingNotFound
			}
			return nil, nil, err
		}
		if err := s.verifyOrConsumeCode(ctx, &session, code); err != nil {
			return nil, nil, err
		}
	} else {
		if !isValidPairingCode(code) {
			return nil, nil, ErrPairingInvalidCode
		}
		found, err := s.findSessionByCode(ctx, code, now, in.UserID, false)
		if err != nil {
			return nil, nil, err
		}
		session = *found
	}
	if err := s.checkSessionUsable(ctx, &session, now); err != nil {
		if errors.Is(err, ErrPairingAlreadyUsed) && strings.TrimSpace(in.PairingID) != "" {
			return nil, nil, ErrPairingAlreadyUsed
		}
		return nil, nil, err
	}

	nodeRow, err := s.q.GetNode(ctx, session.NodeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrPairingNotFound
		}
		return nil, nil, err
	}
	if nodeRow.Status == "removed" {
		return nil, nil, ErrPairingCancelled
	}

	switch session.Status {
	case "pending":
		if nodeRow.Status != "pending" {
			return nil, nil, ErrPairingAlreadyUsed
		}
		if err := s.q.ClaimNodeOwner(ctx, nodeRow.ID, in.Owner.Type, in.Owner.ID, now); err != nil {
			return nil, nil, err
		}
		if err := s.q.ClaimNodePairingSession(ctx, session.ID, in.UserID, now); err != nil {
			return nil, nil, err
		}
		session.Status = "claimed"
		session.ClaimedBy = sql.NullInt64{Int64: in.UserID, Valid: true}
		updated, err := s.q.GetNode(ctx, nodeRow.ID)
		if err != nil {
			return nil, nil, err
		}
		return &updated, &session, nil
	case "claimed":
		if !session.ClaimedBy.Valid || session.ClaimedBy.Int64 != in.UserID {
			return nil, nil, ErrPairingClaimedByOther
		}
		if nodeRow.OwnerType != in.Owner.Type || nodeRow.OwnerID != in.Owner.ID {
			return nil, nil, ErrPairingForbidden
		}
		return &nodeRow, &session, nil
	default:
		return nil, nil, ErrPairingInvalidCode
	}
}

// ConfirmPairingSession is the control-plane confirm step: it verifies the
// caller claimed the session, issues a node token (stored hashed) and moves
// the node to paired/offline. The plaintext token is held in memory only until
// the node polls for it once.
func (s *NodeService) ConfirmPairingSession(ctx context.Context, in ClaimPairingInput) (*store.Node, *store.NodePairingSession, error) {
	now := s.now()
	code := strings.TrimSpace(in.Code)
	if !s.allowRequest(s.claimHits, s.claimRateKey(in.Owner, in.ClientKey), s.claimLimits) {
		return nil, nil, ErrPairingRateLimited
	}

	var session store.NodePairingSession
	var err error
	if strings.TrimSpace(in.PairingID) != "" {
		session, err = s.q.GetNodePairingSession(ctx, strings.TrimSpace(in.PairingID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, ErrPairingNotFound
			}
			return nil, nil, err
		}
		if err := s.verifyOrConsumeCode(ctx, &session, code); err != nil {
			return nil, nil, err
		}
	} else {
		if !isValidPairingCode(code) {
			return nil, nil, ErrPairingInvalidCode
		}
		found, err := s.findSessionByCode(ctx, code, now, in.UserID, true)
		if err != nil {
			return nil, nil, err
		}
		session = *found
	}
	if err := s.checkSessionUsable(ctx, &session, now); err != nil {
		return nil, nil, err
	}
	if session.Status == "pending" {
		return nil, nil, ErrPairingNotClaimed
	}
	if session.Status != "claimed" {
		return nil, nil, ErrPairingInvalidCode
	}
	if !session.ClaimedBy.Valid || session.ClaimedBy.Int64 != in.UserID {
		return nil, nil, ErrPairingClaimedByOther
	}
	nodeRow, err := s.q.GetNode(ctx, session.NodeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrPairingNotFound
		}
		return nil, nil, err
	}
	if nodeRow.OwnerType != in.Owner.Type || nodeRow.OwnerID != in.Owner.ID {
		return nil, nil, ErrPairingForbidden
	}
	if nodeRow.Status == "removed" {
		return nil, nil, ErrPairingCancelled
	}
	if nodeRow.Status != "pending" {
		return nil, nil, ErrPairingAlreadyUsed
	}

	token, err := randomURLToken(32)
	if err != nil {
		return nil, nil, err
	}
	plainToken := "nnt_" + token
	tokenHash := hashNodeToken(plainToken)

	var updated store.Node
	if s.db != nil {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, nil, err
		}
		defer tx.Rollback() //nolint:errcheck
		qtx := store.NewQueriesTx(tx.Raw())
		updated, err = qtx.CompleteNodePairing(ctx, nodeRow.ID, tokenHash, now)
		if err != nil {
			return nil, nil, err
		}
		if updated.Status == "removed" {
			return nil, nil, ErrNodeRemoved
		}
		if err := qtx.ConfirmNodePairingSession(ctx, session.ID, now); err != nil {
			return nil, nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
	} else {
		updated, err = s.q.CompleteNodePairing(ctx, nodeRow.ID, tokenHash, now)
		if err != nil {
			return nil, nil, err
		}
		if updated.Status == "removed" {
			return nil, nil, ErrNodeRemoved
		}
		if err := s.q.ConfirmNodePairingSession(ctx, session.ID, now); err != nil {
			return nil, nil, err
		}
	}
	session.Status = "confirmed"
	session.ConfirmedAt = sql.NullTime{Time: now, Valid: true}

	s.mu.Lock()
	for pid, pt := range s.pendingTokens {
		if !pt.expiresAt.After(now) {
			delete(s.pendingTokens, pid)
		}
	}
	s.pendingTokens[session.ID] = pendingNodeToken{
		nodeID:    nodeRow.ID,
		token:     plainToken,
		expiresAt: now.Add(defaultPendingTokenTTL),
	}
	s.mu.Unlock()

	return &updated, &session, nil
}

// ListNodes returns owner-scoped nodes. Removed nodes are hidden by default.
func (s *NodeService) ListNodes(ctx context.Context, owner OwnerRef, includeRemoved bool) ([]store.Node, error) {
	return s.q.ListNodesByOwner(ctx, store.ListNodesByOwnerParams{
		OwnerType:      owner.Type,
		OwnerID:        owner.ID,
		IncludeRemoved: includeRemoved,
	})
}

func (s *NodeService) nodeForOwner(ctx context.Context, owner OwnerRef, id int64) (*store.Node, error) {
	n, err := s.q.GetNode(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	if n.OwnerType != owner.Type || n.OwnerID != owner.ID {
		return nil, ErrNodeForbidden
	}
	return &n, nil
}

// GetNode returns an owner-scoped node detail.
func (s *NodeService) GetNode(ctx context.Context, owner OwnerRef, id int64) (*store.Node, error) {
	return s.nodeForOwner(ctx, owner, id)
}

// RemoveNode revokes the node token and marks the node removed immediately.
// Any live node connection is closed. Owner isolation is enforced.
func (s *NodeService) RemoveNode(ctx context.Context, owner OwnerRef, id int64) (*store.Node, error) {
	if _, err := s.nodeForOwner(ctx, owner, id); err != nil {
		return nil, err
	}
	now := s.now()
	updated, err := s.q.RevokeNode(ctx, id, now)
	if err != nil {
		return nil, err
	}
	if err := s.q.CancelNodePairingSessionsForNode(ctx, id, now); err != nil {
		return nil, err
	}

	var closeFn func()
	s.mu.Lock()
	for pid, pt := range s.pendingTokens {
		if pt.nodeID == id {
			delete(s.pendingTokens, pid)
		}
	}
	if handle, ok := s.conns[id]; ok {
		delete(s.conns, id)
		closeFn = handle.closeFn
	}
	s.mu.Unlock()
	if closeFn != nil {
		closeFn()
	}
	s.hookMu.RLock()
	removeHook := s.removeHook
	s.hookMu.RUnlock()
	if removeHook != nil {
		removeHook(ctx, &updated)
	}
	return &updated, nil
}

// AuthenticateNodeToken verifies a node bearer token (constant-time digest
// comparison) and enforces that removed/revoked nodes are rejected. It also
// re-validates that the stored public key matches the pinned fingerprint.
func (s *NodeService) AuthenticateNodeToken(ctx context.Context, nodeID int64, token string) (*store.Node, error) {
	token = strings.TrimSpace(token)
	if token == "" || nodeID <= 0 {
		return nil, ErrNodeUnauthorized
	}
	n, err := s.q.GetNode(ctx, nodeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNodeUnauthorized
		}
		return nil, err
	}
	if n.Status == "removed" || n.RevokedAt.Valid || n.TokenHash == "" {
		return nil, ErrNodeUnauthorized
	}
	expected := hashNodeToken(token)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(n.TokenHash)) != 1 {
		return nil, ErrNodeUnauthorized
	}
	pubRaw, err := base64.StdEncoding.DecodeString(n.PublicKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return nil, ErrNodeUnauthorized
	}
	if node.ComputeFingerprint(pubRaw) != n.Fingerprint {
		return nil, ErrNodeUnauthorized
	}
	return &n, nil
}

// NodeHelloInfo is the validated node metadata reported in the handshake.
type NodeHelloInfo struct {
	Version      string
	OS           string
	Arch         string
	Capabilities string
}

// AttachConnection marks the node online, stores the latest capability info
// and registers the live connection (superseding/closing any previous one).
// It refuses removed nodes.
func (s *NodeService) AttachConnection(ctx context.Context, nodeID int64, info NodeHelloInfo, closeFn func()) (uint64, *store.Node, error) {
	return s.AttachConnectionWithSender(ctx, nodeID, info, closeFn, nil)
}

// AttachConnectionWithSender is AttachConnection plus a live frame sender used
// by SendCommand to push job commands to the node.
func (s *NodeService) AttachConnectionWithSender(ctx context.Context, nodeID int64, info NodeHelloInfo, closeFn func(), sendFn func([]byte) error) (uint64, *store.Node, error) {
	caps := strings.TrimSpace(info.Capabilities)
	if caps == "" {
		caps = "{}"
	}
	if !json.Valid([]byte(caps)) || len(caps) > 64*1024 {
		return 0, nil, ErrInvalidNodeIdentity
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.q.GetNode(ctx, nodeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil, ErrNodeUnauthorized
		}
		return 0, nil, err
	}
	if current.Status == "removed" || current.RevokedAt.Valid {
		return 0, nil, ErrNodeUnauthorized
	}
	if err := s.q.UpdateNodeOnline(ctx, nodeID, strings.TrimSpace(info.Version), strings.TrimSpace(info.OS), strings.TrimSpace(info.Arch), caps, now); err != nil {
		return 0, nil, err
	}
	if old, ok := s.conns[nodeID]; ok {
		delete(s.conns, nodeID)
		if old.closeFn != nil {
			old.closeFn()
		}
	}
	updated, err := s.q.GetNode(ctx, nodeID)
	if err != nil {
		return 0, nil, err
	}
	if updated.Status == "removed" {
		return 0, nil, ErrNodeUnauthorized
	}
	s.connSeq++
	connID := s.connSeq
	s.conns[nodeID] = &nodeConnHandle{id: connID, closeFn: closeFn, sendFn: sendFn}
	s.hookMu.RLock()
	connectHook := s.connectHook
	s.hookMu.RUnlock()
	if connectHook != nil {
		go connectHook(context.Background(), nodeID)
	}
	return connID, &updated, nil
}

// UnregisterConnection marks the node offline when its connection ends. It is
// a no-op if the connection has been superseded or the node was removed.
func (s *NodeService) UnregisterConnection(nodeID int64, connID uint64) {
	s.mu.Lock()
	matched := false
	if cur, ok := s.conns[nodeID]; ok && cur.id == connID {
		delete(s.conns, nodeID)
		matched = true
	}
	s.mu.Unlock()
	if !matched {
		return
	}
	_ = s.q.UpdateNodeOffline(context.Background(), nodeID, s.now())
	s.hookMu.RLock()
	disconnectHook := s.disconnectHook
	s.hookMu.RUnlock()
	if disconnectHook != nil {
		disconnectHook(context.Background(), nodeID)
	}
}

// IsNodeConnected reports whether a live connection is registered (in-memory).
func (s *NodeService) IsNodeConnected(nodeID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.conns[nodeID]
	return ok
}

// TouchNode updates last_seen on heartbeat.
func (s *NodeService) TouchNode(ctx context.Context, nodeID int64, at time.Time) error {
	if at.IsZero() {
		at = s.now()
	}
	return s.q.TouchNodeLastSeen(ctx, nodeID, at)
}

// SaveInventory persists the latest node inventory snapshot and last_seen.
// The stored inventory is retained while the node is offline.
func (s *NodeService) SaveInventory(ctx context.Context, nodeID int64, inventoryJSON string, at time.Time) error {
	if !json.Valid([]byte(inventoryJSON)) || len(inventoryJSON) > node.MaxInventoryBytes {
		return ErrInvalidInventory
	}
	if at.IsZero() {
		at = s.now()
	}
	return s.q.SaveNodeInventory(ctx, nodeID, inventoryJSON, at)
}
