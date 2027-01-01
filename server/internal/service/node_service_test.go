package service_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

type nodeIdentity struct {
	pub string
	fp  string
	id  *pairingcrypto.Identity
}

func newSvcIdentity(t *testing.T) nodeIdentity {
	t.Helper()
	id, err := pairingcrypto.GenerateIdentity()
	if err != nil {
		t.Fatalf("GenerateIdentity: %v", err)
	}
	return nodeIdentity{
		pub: base64.StdEncoding.EncodeToString(id.EdPub),
		fp:  node.ComputeFingerprint(id.EdPub),
		id:  id,
	}
}

func setupNodeService(t *testing.T) (*service.NodeService, *store.Queries, *sql.DB) {
	t.Helper()
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	svc := service.NewNodeService(q, store.Wrap(db))
	svc.SetRateLimits(0, 0, 0)
	return svc, q, db
}

func createPairing(t *testing.T, svc *service.NodeService, ident nodeIdentity, clientKey string) *service.PairingSessionCreated {
	t.Helper()
	created, err := svc.CreatePairingSession(context.Background(), service.CreatePairingSessionInput{
		PublicKey:    ident.pub,
		Fingerprint:  ident.fp,
		Name:         "test-node",
		OS:           "linux",
		Arch:         "arm64",
		Version:      "1.2.3",
		Capabilities: json.RawMessage(`{"os":"linux","arch":"arm64"}`),
		ClientKey:    clientKey,
	})
	if err != nil {
		t.Fatalf("CreatePairingSession: %v", err)
	}
	return created
}

func pairFully(t *testing.T, svc *service.NodeService, owner service.OwnerRef, uid int64, ident nodeIdentity) (*store.Node, string, *service.PairingSessionCreated) {
	t.Helper()
	ctx := context.Background()
	created := createPairing(t, svc, ident, "client")
	claimed, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner, UserID: uid, ClientKey: "client",
	})
	if err != nil {
		t.Fatalf("ClaimPairingSession: %v", err)
	}
	if claimed.OwnerID != owner.ID || claimed.OwnerType != owner.Type {
		t.Fatalf("claimed owner = %s:%d, want %s:%d", claimed.OwnerType, claimed.OwnerID, owner.Type, owner.ID)
	}
	confirmed, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner, UserID: uid, ClientKey: "client",
	})
	if err != nil {
		t.Fatalf("ConfirmPairingSession: %v", err)
	}
	polled, err := svc.PollPairingSession(ctx, created.PairingID, created.PairSecret)
	if err != nil {
		t.Fatalf("PollPairingSession: %v", err)
	}
	if polled.NodeToken == "" {
		t.Fatal("confirm did not deliver node token on first poll")
	}
	if confirmed.Status != "offline" {
		t.Fatalf("node status after confirm = %q, want offline", confirmed.Status)
	}
	return confirmed, polled.NodeToken, created
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestNodePairingFlow_OwnerIsolationAndRevocation(t *testing.T) {
	svc, q, _ := setupNodeService(t)
	ctx := context.Background()
	ident := newSvcIdentity(t)
	owner1 := service.OwnerRef{Type: "user", ID: 1}
	owner2 := service.OwnerRef{Type: "user", ID: 2}

	created, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident.pub, Fingerprint: ident.fp, Name: "n1", OS: "linux", Arch: "arm64", Version: "v1",
		ClientKey: "k",
	})
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}
	if len(created.Code) != 6 {
		t.Fatalf("pairing code %q is not 6 digits", created.Code)
	}
	for _, ch := range created.Code {
		if ch < '0' || ch > '9' {
			t.Fatalf("pairing code %q contains non-digit", created.Code)
		}
	}
	if created.TTLSeconds != 600 {
		t.Fatalf("ttl = %d, want 600", created.TTLSeconds)
	}
	if created.PairSecret == "" || created.PairingID == "" {
		t.Fatal("missing pairing id/secret")
	}
	if time.Until(created.ExpiresAt) < 9*time.Minute || time.Until(created.ExpiresAt) > 11*time.Minute {
		t.Fatalf("expires_at out of expected range: %v", created.ExpiresAt)
	}

	// Pending node is unowned until claimed.
	pendingNode, err := q.GetNode(ctx, created.NodeID)
	if err != nil {
		t.Fatalf("GetNode pending: %v", err)
	}
	if pendingNode.Status != "pending" || pendingNode.OwnerID != 0 {
		t.Fatalf("pending node = status:%s owner:%d", pendingNode.Status, pendingNode.OwnerID)
	}
	if pendingNode.Fingerprint != ident.fp {
		t.Fatalf("stored fingerprint = %q, want %q", pendingNode.Fingerprint, ident.fp)
	}

	// Node polls pending status with the right secret; wrong secret is rejected.
	poll, err := svc.PollPairingSession(ctx, created.PairingID, created.PairSecret)
	if err != nil {
		t.Fatalf("poll pending: %v", err)
	}
	if poll.Status != "pending" || poll.NodeID != created.NodeID || poll.NodeToken != "" {
		t.Fatalf("unexpected pending poll: %+v", poll)
	}
	if _, err := svc.PollPairingSession(ctx, created.PairingID, "wrong-secret"); !errors.Is(err, service.ErrPairingSecretInvalid) {
		t.Fatalf("wrong secret err = %v, want ErrPairingSecretInvalid", err)
	}

	// Claim with wrong code + pairing id fails without consuming session.
	wrongCode := "000000"
	if wrongCode == created.Code {
		wrongCode = "000001"
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: wrongCode, Owner: owner1, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingInvalidCode) {
		t.Fatalf("wrong code err = %v, want ErrPairingInvalidCode", err)
	}

	// Claim by user 1 binds the node to user 1.
	claimed, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed.OwnerType != "user" || claimed.OwnerID != 1 || claimed.Status != "pending" {
		t.Fatalf("claimed node = %+v", claimed)
	}

	// Cross-owner claim/confirm rejected.
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner2, UserID: 2, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingClaimedByOther) {
		t.Fatalf("cross-owner claim err = %v", err)
	}
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner2, UserID: 2, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingClaimedByOther) {
		t.Fatalf("cross-owner confirm err = %v", err)
	}
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner2, UserID: 2, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingClaimedByOther) {
		t.Fatalf("cross-owner confirm(by id) err = %v", err)
	}

	// Confirm by owner 1 issues token and marks node paired/offline.
	confirmed, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if confirmed.Status != "offline" || !confirmed.PairedAt.Valid || confirmed.PairedAt.Time.IsZero() {
		t.Fatalf("confirmed node = %+v", confirmed)
	}
	if len(confirmed.TokenHash) != 64 {
		t.Fatalf("token hash not stored correctly: %q", confirmed.TokenHash)
	}
	if confirmed.TokenIssuedAt.Valid == false {
		t.Fatal("token_issued_at not set")
	}

	// Second poll returns token once; later polls return confirmed without token.
	polled, err := svc.PollPairingSession(ctx, created.PairingID, created.PairSecret)
	if err != nil {
		t.Fatalf("poll confirmed: %v", err)
	}
	if polled.Status != "confirmed" || !strings.HasPrefix(polled.NodeToken, "nnt_") {
		t.Fatalf("unexpected confirmed poll: %+v", polled)
	}
	token := polled.NodeToken
	if confirmed.TokenHash != sha256Hex(token) {
		t.Fatal("stored token_hash does not match sha256 of issued token")
	}
	if strings.Contains(confirmed.TokenHash, token) {
		t.Fatal("token hash must not contain plaintext token")
	}
	again, err := svc.PollPairingSession(ctx, created.PairingID, created.PairSecret)
	if err != nil {
		t.Fatalf("second poll: %v", err)
	}
	if again.Status != "confirmed" || again.NodeToken != "" {
		t.Fatalf("expected token delivered only once, got %+v", again)
	}

	// Reuse of one-time code/session rejected.
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingAlreadyUsed) {
		t.Fatalf("re-claim err = %v, want ErrPairingAlreadyUsed", err)
	}
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingAlreadyUsed) {
		t.Fatalf("re-confirm err = %v, want ErrPairingAlreadyUsed", err)
	}

	// Same identity cannot start a second pairing while active.
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident.pub, Fingerprint: ident.fp, Name: "again", ClientKey: "k",
	}); !errors.Is(err, service.ErrNodeFingerprintConflict) {
		t.Fatalf("duplicate fingerprint err = %v, want ErrNodeFingerprintConflict", err)
	}

	// Owner isolation: user 2 sees no nodes and cannot read/remove user 1's node.
	list1, err := svc.ListNodes(ctx, owner1, false)
	if err != nil || len(list1) != 1 || list1[0].ID != confirmed.ID {
		t.Fatalf("owner1 list = %+v err=%v", list1, err)
	}
	list2, err := svc.ListNodes(ctx, owner2, false)
	if err != nil || len(list2) != 0 {
		t.Fatalf("owner2 list = %+v err=%v", list2, err)
	}
	if _, err := svc.GetNode(ctx, owner2, confirmed.ID); !errors.Is(err, service.ErrNodeForbidden) {
		t.Fatalf("cross-owner get err = %v, want ErrNodeForbidden", err)
	}
	if _, err := svc.RemoveNode(ctx, owner2, confirmed.ID); !errors.Is(err, service.ErrNodeForbidden) {
		t.Fatalf("cross-owner remove err = %v, want ErrNodeForbidden", err)
	}
	if _, err := svc.GetNode(ctx, owner1, 9999); !errors.Is(err, service.ErrNodeNotFound) {
		t.Fatalf("missing node err = %v, want ErrNodeNotFound", err)
	}

	// Token authentication before removal works; wrong token rejected.
	authed, err := svc.AuthenticateNodeToken(ctx, confirmed.ID, token)
	if err != nil || authed.ID != confirmed.ID {
		t.Fatalf("AuthenticateNodeToken valid = %+v err=%v", authed, err)
	}
	if _, err := svc.AuthenticateNodeToken(ctx, confirmed.ID, token+"x"); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatalf("wrong token err = %v, want ErrNodeUnauthorized", err)
	}

	// Removal revokes token immediately and marks removed.
	removed, err := svc.RemoveNode(ctx, owner1, confirmed.ID)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if removed.Status != "removed" || !removed.RevokedAt.Valid || removed.TokenHash != "" {
		t.Fatalf("removed node = %+v", removed)
	}
	if _, err := svc.AuthenticateNodeToken(ctx, confirmed.ID, token); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatalf("revoked token err = %v, want ErrNodeUnauthorized", err)
	}
	list1, _ = svc.ListNodes(ctx, owner1, false)
	if len(list1) != 0 {
		t.Fatalf("removed node should be hidden from default list: %+v", list1)
	}
	listAll, _ := svc.ListNodes(ctx, owner1, true)
	if len(listAll) != 1 || listAll[0].Status != "removed" {
		t.Fatalf("includeRemoved list = %+v", listAll)
	}

	// Removed identity can be re-paired; old token stays invalid.
	reCreated := createPairing(t, svc, ident, "k")
	if reCreated.NodeID != confirmed.ID {
		t.Fatalf("re-pair should reuse node row %d, got %d", confirmed.ID, reCreated.NodeID)
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: reCreated.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	}); err != nil {
		t.Fatalf("re-claim: %v", err)
	}
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: reCreated.PairingID, Code: reCreated.Code, Owner: owner1, UserID: 1, ClientKey: "k",
	}); err != nil {
		t.Fatalf("re-confirm: %v", err)
	}
	newPoll, err := svc.PollPairingSession(ctx, reCreated.PairingID, reCreated.PairSecret)
	if err != nil || newPoll.NodeToken == "" {
		t.Fatalf("re-pair poll = %+v err=%v", newPoll, err)
	}
	if _, err := svc.AuthenticateNodeToken(ctx, confirmed.ID, token); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatal("old token should remain invalid after re-pair")
	}
	if _, err := svc.AuthenticateNodeToken(ctx, confirmed.ID, newPoll.NodeToken); err != nil {
		t.Fatalf("new token rejected: %v", err)
	}
}

func TestNodePairingExpiryAndAttemptLimit(t *testing.T) {
	svc, _, _ := setupNodeService(t)
	ctx := context.Background()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })
	svc.SetPairingTTL(10 * time.Minute)
	owner := service.OwnerRef{Type: "user", ID: 1}

	// Expiry: poll/claim/confirm all report expired.
	ident := newSvcIdentity(t)
	created := createPairing(t, svc, ident, "k")
	now = now.Add(11 * time.Minute)
	if _, err := svc.PollPairingSession(ctx, created.PairingID, created.PairSecret); !errors.Is(err, service.ErrPairingExpired) {
		t.Fatalf("poll expired err = %v, want ErrPairingExpired", err)
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: created.Code, Owner: owner, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingExpired) {
		t.Fatalf("claim expired err = %v, want ErrPairingExpired", err)
	}
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created.PairingID, Code: created.Code, Owner: owner, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingExpired) {
		t.Fatalf("confirm expired err = %v, want ErrPairingExpired", err)
	}

	// Attempt limit: wrong code via pairing_id consumes attempts.
	svc.SetMaxPairingAttempts(3)
	now = now.Add(time.Minute)
	ident2 := newSvcIdentity(t)
	created2 := createPairing(t, svc, ident2, "k")
	wrong := "000000"
	if wrong == created2.Code {
		wrong = "000001"
	}
	for i := 0; i < 2; i++ {
		_, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
			PairingID: created2.PairingID, Code: wrong, Owner: owner, UserID: 1, ClientKey: "k",
		})
		if !errors.Is(err, service.ErrPairingInvalidCode) {
			t.Fatalf("wrong code #%d err = %v, want ErrPairingInvalidCode", i+1, err)
		}
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created2.PairingID, Code: wrong, Owner: owner, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingTooManyAttempts) {
		t.Fatalf("third wrong code err = %v, want ErrPairingTooManyAttempts", err)
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created2.PairingID, Code: created2.Code, Owner: owner, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingTooManyAttempts) {
		t.Fatalf("correct code after limit err = %v, want ErrPairingTooManyAttempts", err)
	}

	// Confirm before claim is rejected.
	ident3 := newSvcIdentity(t)
	created3 := createPairing(t, svc, ident3, "k")
	if _, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: created3.PairingID, Code: created3.Code, Owner: owner, UserID: 1, ClientKey: "k",
	}); !errors.Is(err, service.ErrPairingNotClaimed) {
		t.Fatalf("confirm before claim err = %v, want ErrPairingNotClaimed", err)
	}
}

func TestNodePairingRateLimits(t *testing.T) {
	svc, _, _ := setupNodeService(t)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 1}

	svc.SetRateLimits(2, 0, time.Minute)
	for i := 0; i < 2; i++ {
		ident := newSvcIdentity(t)
		if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
			PublicKey: ident.pub, Fingerprint: ident.fp, Name: "n", ClientKey: "same-ip",
		}); err != nil {
			t.Fatalf("create #%d: %v", i+1, err)
		}
	}
	ident := newSvcIdentity(t)
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident.pub, Fingerprint: ident.fp, Name: "n", ClientKey: "same-ip",
	}); !errors.Is(err, service.ErrPairingRateLimited) {
		t.Fatalf("third create err = %v, want ErrPairingRateLimited", err)
	}

	// Different client key is unaffected.
	ident2 := newSvcIdentity(t)
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident2.pub, Fingerprint: ident2.fp, Name: "n", ClientKey: "other-ip",
	}); err != nil {
		t.Fatalf("other ip create failed: %v", err)
	}

	// Claim rate limit.
	svc.SetRateLimits(0, 2, time.Minute)
	for i := 0; i < 2; i++ {
		if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
			Code: "123456", Owner: owner, UserID: 1, ClientKey: "claim-ip",
		}); err == nil {
			t.Fatal("expected claim error for unknown code")
		}
	}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		Code: "123456", Owner: owner, UserID: 1, ClientKey: "claim-ip",
	}); !errors.Is(err, service.ErrPairingRateLimited) {
		t.Fatalf("third claim err = %v, want ErrPairingRateLimited", err)
	}
}

func TestNodeConnectionLifecycleAndInventory(t *testing.T) {
	svc, q, _ := setupNodeService(t)
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 1}
	ident := newSvcIdentity(t)
	n, token, _ := pairFully(t, svc, owner, 1, ident)
	if n.Status != "offline" {
		t.Fatalf("initial status = %q, want offline", n.Status)
	}

	closed := 0
	connID, online, err := svc.AttachConnection(ctx, n.ID, service.NodeHelloInfo{
		Version: "2.0.0", OS: "linux", Arch: "amd64", Capabilities: `{"os":"linux","clis":[]}`,
	}, func() { closed++ })
	if err != nil {
		t.Fatalf("AttachConnection: %v", err)
	}
	if online.Status != "online" || online.Version != "2.0.0" || online.Os != "linux" || online.Arch != "amd64" {
		t.Fatalf("online node = %+v", online)
	}
	if !svc.IsNodeConnected(n.ID) || online.LastSeen.Valid == false {
		t.Fatal("expected connected node with last_seen set")
	}
	if online.Capabilities != `{"os":"linux","clis":[]}` {
		t.Fatalf("capabilities = %q", online.Capabilities)
	}

	// Inventory save + validation.
	invJSON := `{"generated_at":"2027-01-01T00:00:00Z","source":"mock","bot_count":2,"task_count":1,"bots":[{"id":1,"name":"alpha","status":"active"}],"tasks":[{"id":3,"title":"t","status":"running"}]}`
	if err := svc.SaveInventory(ctx, n.ID, invJSON, time.Time{}); err != nil {
		t.Fatalf("SaveInventory: %v", err)
	}
	if err := svc.SaveInventory(ctx, n.ID, `{bad json`, time.Time{}); !errors.Is(err, service.ErrInvalidInventory) {
		t.Fatalf("invalid inventory err = %v, want ErrInvalidInventory", err)
	}
	got, err := svc.GetNode(ctx, owner, n.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.Inventory != invJSON {
		t.Fatalf("stored inventory = %q", got.Inventory)
	}
	if !got.LastSeen.Valid || got.LastSeen.Time.Before(time.Now().Add(-time.Minute)) {
		t.Fatalf("last_seen not updated: %+v", got.LastSeen)
	}

	// Touch last_seen.
	oldSeen := got.LastSeen.Time
	future := time.Now().UTC().Add(5 * time.Second)
	if err := svc.TouchNode(ctx, n.ID, future); err != nil {
		t.Fatalf("TouchNode: %v", err)
	}
	got, _ = svc.GetNode(ctx, owner, n.ID)
	if !got.LastSeen.Time.After(oldSeen) {
		t.Fatal("last_seen did not advance on heartbeat")
	}

	// Disconnect -> offline; inventory retained.
	svc.UnregisterConnection(n.ID, connID)
	got, _ = svc.GetNode(ctx, owner, n.ID)
	if got.Status != "offline" || svc.IsNodeConnected(n.ID) {
		t.Fatalf("after disconnect status=%s connected=%v", got.Status, svc.IsNodeConnected(n.ID))
	}
	if got.Inventory != invJSON {
		t.Fatalf("inventory cleared on offline: %q", got.Inventory)
	}

	// Reconnect -> online; stale conn unregister must not clobber new conn.
	connID2, online2, err := svc.AttachConnection(ctx, n.ID, service.NodeHelloInfo{
		Version: "2.0.1", OS: "linux", Arch: "amd64", Capabilities: `{}`,
	}, func() { closed++ })
	if err != nil || online2.Status != "online" {
		t.Fatalf("reconnect: %+v err=%v", online2, err)
	}
	svc.UnregisterConnection(n.ID, connID)
	if !svc.IsNodeConnected(n.ID) {
		t.Fatal("stale connection unregister clobbered active connection")
	}
	got, _ = svc.GetNode(ctx, owner, n.ID)
	if got.Status != "online" {
		t.Fatalf("status after stale unregister = %q, want online", got.Status)
	}
	if got.Inventory != invJSON {
		t.Fatal("inventory lost across reconnect")
	}

	// Remove with a live connection closes it and refuses further attach.
	removed, err := svc.RemoveNode(ctx, owner, n.ID)
	if err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	if removed.Status != "removed" || closed != 1 {
		t.Fatalf("remove status=%s closed=%d", removed.Status, closed)
	}
	if svc.IsNodeConnected(n.ID) {
		t.Fatal("connection still registered after remove")
	}
	if _, _, err := svc.AttachConnection(ctx, n.ID, service.NodeHelloInfo{Capabilities: `{}`}, func() {}); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatalf("attach removed err = %v, want ErrNodeUnauthorized", err)
	}
	if _, err := svc.AuthenticateNodeToken(ctx, n.ID, token); !errors.Is(err, service.ErrNodeUnauthorized) {
		t.Fatalf("removed token err = %v, want ErrNodeUnauthorized", err)
	}
	_ = connID2
	_ = q
}

func TestNodePendingRePairCancelsPreviousSession(t *testing.T) {
	svc, _, _ := setupNodeService(t)
	ctx := context.Background()
	ident := newSvcIdentity(t)
	first := createPairing(t, svc, ident, "k")
	second := createPairing(t, svc, ident, "k")
	if first.PairingID == second.PairingID || first.NodeID != second.NodeID {
		t.Fatalf("unexpected re-pair ids: first=%+v second=%+v", first, second)
	}
	if _, err := svc.PollPairingSession(ctx, first.PairingID, first.PairSecret); !errors.Is(err, service.ErrPairingCancelled) {
		t.Fatalf("old session err = %v, want ErrPairingCancelled", err)
	}
	if _, err := svc.PollPairingSession(ctx, second.PairingID, second.PairSecret); err != nil {
		t.Fatalf("new session poll: %v", err)
	}
}

func TestNodeInvalidIdentityAndCapabilities(t *testing.T) {
	svc, _, _ := setupNodeService(t)
	ctx := context.Background()
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: "not-base64", Name: "n",
	}); !errors.Is(err, service.ErrInvalidNodeIdentity) {
		t.Fatalf("bad pubkey err = %v", err)
	}
	ident := newSvcIdentity(t)
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident.pub, Fingerprint: "mismatch", Name: "n",
	}); !errors.Is(err, service.ErrInvalidNodeIdentity) {
		t.Fatalf("fingerprint mismatch err = %v", err)
	}
	if _, err := svc.CreatePairingSession(ctx, service.CreatePairingSessionInput{
		PublicKey: ident.pub, Capabilities: json.RawMessage(`{bad`), Name: "n",
	}); !errors.Is(err, service.ErrInvalidNodeIdentity) {
		t.Fatalf("bad capabilities err = %v", err)
	}
}
