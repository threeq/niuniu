package main

import (
	"bytes"
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func setupNodeCLIControlPlane(t *testing.T) (*httptest.Server, *service.NodeService, *store.Queries, *sql.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	svc := service.NewNodeService(q, store.Wrap(db))
	svc.SetRateLimits(0, 0, 0)
	authz := service.NewAuthz(q, db)
	h := api.NewNodeHandler(svc, authz)
	h.DB = db
	h.HeartbeatInterval = 40 * time.Millisecond
	h.HeartbeatTimeout = 500 * time.Millisecond

	r := gin.New()
	r.POST("/api/node-pairing/sessions", h.StartPairing)
	r.GET("/api/node-pairing/sessions/:id", h.PollPairing)
	r.GET("/ws/nodes/:id", h.NodeChannel)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, svc, q, db
}

func stubNodeProbe(t *testing.T) {
	t.Helper()
	orig := probeCapabilities
	probeCapabilities = func(version string) node.Capabilities {
		return node.Capabilities{
			OS: "testos", Arch: "testarch", Version: version,
			CLIs:       []node.CLIInfo{{Name: "claude", Available: true}},
			Toolchains: []string{"git"},
			GPUs:       []node.GPUInfo{},
		}
	}
	t.Cleanup(func() { probeCapabilities = orig })
}

var (
	pairCodeRE = regexp.MustCompile(`pairing_code: (\d{6})`)
	pairIDRE   = regexp.MustCompile(`pairing_id: (\S+)`)
)

func waitForOutput(t *testing.T, buf *syncBuffer, re *regexp.Regexp, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(buf.String()); len(m) == 2 {
			return m[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for output pattern %q; output=%q", re.String(), buf.String())
	return ""
}

func waitForNodeStatus(t *testing.T, svc *service.NodeService, owner service.OwnerRef, id int64, want string, timeout time.Duration) *store.Node {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		n, err := svc.GetNode(context.Background(), owner, id)
		if err == nil && n.Status == want {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
	n, _ := svc.GetNode(context.Background(), owner, id)
	t.Fatalf("timed out waiting for node %d status %q (last=%+v)", id, want, n)
	return nil
}

func claimConfirmViaService(t *testing.T, svc *service.NodeService, pairingID, code string) *store.Node {
	t.Helper()
	ctx := context.Background()
	owner := service.OwnerRef{Type: "user", ID: 1}
	if _, _, err := svc.ClaimPairingSession(ctx, service.ClaimPairingInput{
		PairingID: pairingID, Code: code, Owner: owner, UserID: 1, ClientKey: "cli-test",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	n, _, err := svc.ConfirmPairingSession(ctx, service.ClaimPairingInput{
		PairingID: pairingID, Code: code, Owner: owner, UserID: 1, ClientKey: "cli-test",
	})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	return n
}

func TestNodeCLI_InitAndStatus(t *testing.T) {
	dir := t.TempDir()
	var out, errOut syncBuffer
	if err := executeNodeCommand(context.Background(), []string{"init", "--data-dir", dir}, &out, &errOut); err != nil {
		t.Fatalf("node init: %v (stderr=%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "generated new node identity") || !strings.Contains(out.String(), "fingerprint: ") {
		t.Fatalf("unexpected init output: %s", out.String())
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(node.IdentityPath(dir))
		if err != nil {
			t.Fatalf("stat identity: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("identity perm = %o, want 0600", fi.Mode().Perm())
		}
	}
	// Second init loads existing identity.
	out.Reset()
	if err := executeNodeCommand(context.Background(), []string{"init", "--data-dir", dir}, &out, &errOut); err != nil {
		t.Fatalf("node init reload: %v", err)
	}
	if !strings.Contains(out.String(), "loaded existing node identity") {
		t.Fatalf("expected reload output, got %s", out.String())
	}
	// Status before pairing.
	out.Reset()
	if err := executeNodeCommand(context.Background(), []string{"status", "--data-dir", dir}, &out, &errOut); err != nil {
		t.Fatalf("node status: %v", err)
	}
	if !strings.Contains(out.String(), "pairing: not paired") {
		t.Fatalf("unexpected unpaired status: %s", out.String())
	}
}

func TestNodeCLI_PairRunAndInventory(t *testing.T) {
	stubNodeProbe(t)
	srv, svc, _, _ := setupNodeCLIControlPlane(t)
	dir := t.TempDir()
	out := &syncBuffer{}
	errOut := &syncBuffer{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pairErr := make(chan error, 1)
	go func() {
		pairErr <- executeNodeCommand(ctx, []string{
			"pair", "--server", srv.URL, "--data-dir", dir, "--name", "cli-node",
			"--timeout", "5s", "--poll-interval", "20ms",
		}, out, errOut)
	}()
	code := waitForOutput(t, out, pairCodeRE, 3*time.Second)
	pairingID := waitForOutput(t, out, pairIDRE, 3*time.Second)
	nodeRow := claimConfirmViaService(t, svc, pairingID, code)
	select {
	case err := <-pairErr:
		if err != nil {
			t.Fatalf("pair command: %v (out=%s stderr=%s)", err, out.String(), errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("pair command did not finish; out=%s err=%s", out.String(), errOut.String())
	}

	creds, err := node.LoadCredentials(dir)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	if creds.NodeID != nodeRow.ID || !strings.HasPrefix(creds.NodeToken, "nnt_") {
		t.Fatalf("unexpected credentials node_id=%d", creds.NodeID)
	}
	if strings.Contains(out.String(), creds.NodeToken) || strings.Contains(errOut.String(), creds.NodeToken) {
		t.Fatal("node token leaked to CLI output")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(node.CredentialsPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("credentials perm = %o, want 0600", fi.Mode().Perm())
		}
	}

	// Status after pairing prints node id/server but never the token.
	out.Reset()
	if err := executeNodeCommand(context.Background(), []string{"status", "--data-dir", dir}, out, errOut); err != nil {
		t.Fatalf("node status: %v", err)
	}
	if !strings.Contains(out.String(), "pairing: paired") || !strings.Contains(out.String(), "node_id: ") {
		t.Fatalf("unexpected paired status: %s", out.String())
	}
	if strings.Contains(out.String(), creds.NodeToken) {
		t.Fatal("status output leaked node token")
	}

	// Seed a local read-only inventory database.
	invPath := dir + "/inventory.db"
	idb, err := sql.Open("sqlite", invPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE bots (id INTEGER PRIMARY KEY, name TEXT, status TEXT)`,
		`CREATE TABLE sessions (id INTEGER PRIMARY KEY, kind TEXT, title TEXT, status TEXT, bot_id INTEGER)`,
		`INSERT INTO bots (id, name, status) VALUES (1, 'alpha-bot', 'active')`,
		`INSERT INTO sessions (id, kind, title, status, bot_id) VALUES (2, 'agent', 'existing-task', 'running', 1)`,
	} {
		if _, err := idb.Exec(stmt); err != nil {
			t.Fatalf("seed inventory: %v", err)
		}
	}
	_ = idb.Close()

	// Run node mode: connects outbound, reports capabilities/heartbeat/inventory.
	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	runOut := &syncBuffer{}
	runErrOut := &syncBuffer{}
	runDone := make(chan error, 1)
	go func() {
		runDone <- executeNodeCommand(runCtx, []string{
			"run", "--server", srv.URL, "--data-dir", dir, "--heartbeat", "40ms",
			"--inventory-db", invPath, "--poll-interval", "20ms",
		}, runOut, runErrOut)
	}()
	owner := service.OwnerRef{Type: "user", ID: 1}
	waitForNodeStatus(t, svc, owner, creds.NodeID, "online", 4*time.Second)

	deadline := time.Now().Add(3 * time.Second)
	var online *store.Node
	for time.Now().Before(deadline) {
		n, err := svc.GetNode(context.Background(), owner, creds.NodeID)
		if err == nil && strings.Contains(n.Inventory, "alpha-bot") && strings.Contains(n.Capabilities, "testos") {
			online = n
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if online == nil {
		n, _ := svc.GetNode(context.Background(), owner, creds.NodeID)
		t.Fatalf("inventory/capabilities not reported: %+v out=%s", n, runOut.String())
	}
	if online.Version == "" {
		t.Fatalf("version not reported: %+v", online)
	}
	if !strings.Contains(online.Inventory, "existing-task") || !strings.Contains(online.Inventory, `"bot_count":1`) {
		t.Fatalf("unexpected inventory: %s", online.Inventory)
	}

	cancelRun()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run command returned error: %v (out=%s err=%s)", err, runOut.String(), runErrOut.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("run command did not stop on cancel; out=%s", runOut.String())
	}
	waitForNodeStatus(t, svc, owner, creds.NodeID, "offline", 3*time.Second)
	if !strings.Contains(runOut.String(), "connected:") || !strings.Contains(runOut.String(), "node stopped") {
		t.Fatalf("unexpected run output: %s", runOut.String())
	}
	if strings.Contains(runOut.String(), creds.NodeToken) || strings.Contains(runErrOut.String(), creds.NodeToken) {
		t.Fatal("run output leaked node token")
	}
	after, _ := svc.GetNode(context.Background(), owner, creds.NodeID)
	if !strings.Contains(after.Inventory, "alpha-bot") {
		t.Fatal("inventory lost after node went offline")
	}
}

func TestNodeCLI_RunAutoPairsWhenUnpaired(t *testing.T) {
	stubNodeProbe(t)
	srv, svc, _, _ := setupNodeCLIControlPlane(t)
	dir := t.TempDir()
	out := &syncBuffer{}
	errOut := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- executeNodeCommand(ctx, []string{
			"run", "--server", srv.URL, "--data-dir", dir, "--heartbeat", "40ms",
			"--pair-timeout", "5s", "--poll-interval", "20ms",
		}, out, errOut)
	}()
	code := waitForOutput(t, out, pairCodeRE, 3*time.Second)
	pairingID := waitForOutput(t, out, pairIDRE, 3*time.Second)
	nodeRow := claimConfirmViaService(t, svc, pairingID, code)
	owner := service.OwnerRef{Type: "user", ID: 1}
	waitForNodeStatus(t, svc, owner, nodeRow.ID, "online", 4*time.Second)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run error: %v out=%s err=%s", err, out.String(), errOut.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("run did not stop")
	}
	creds, err := node.LoadCredentials(dir)
	if err != nil || creds.NodeID != nodeRow.ID {
		t.Fatalf("credentials after auto-pair: %+v err=%v", creds, err)
	}
}
