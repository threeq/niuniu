package service

import (
	"context"
	"database/sql"
	"net/http"
	"sync"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/imbot"
	"github.com/niuniu-dev/niuniu/internal/store"
	_ "modernc.org/sqlite"
)

// --- test doubles -----------------------------------------------------------

type recordAdapter struct {
	mu     sync.Mutex
	pushes []imbot.OutboundMessage
}

func (a *recordAdapter) Type() imbot.ChannelType { return imbot.ChannelLark }
func (a *recordAdapter) Connect(ctx context.Context, _ imbot.Credential, _ imbot.InboundHandler) error {
	<-ctx.Done()
	return nil
}
func (a *recordAdapter) Push(_ context.Context, _ imbot.Credential, msg imbot.OutboundMessage) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pushes = append(a.pushes, msg)
	return nil
}
func (a *recordAdapter) VerifyWebhook(*http.Request, imbot.Credential) (imbot.InboundEvent, error) {
	return imbot.InboundEvent{}, nil
}
func (a *recordAdapter) Challenge(*http.Request) ([]byte, bool) { return nil, false }

type fakeRouter struct {
	mu       sync.Mutex
	queue    []PlanTarget
	calls    int
	lastPID  int64
	lastText string
	lastHint RouteHint
	q        *store.Queries
}

func (r *fakeRouter) RouteInProject(_ context.Context, _ OwnerRef, projectID int64, text string, hint RouteHint) (PlanTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastPID = projectID
	r.lastText = text
	r.lastHint = hint
	if len(r.queue) == 0 {
		return PlanTarget{}, nil
	}
	t := r.queue[0]
	r.queue = r.queue[1:]
	return t, nil
}

type deliverCall struct {
	workspaceID int64
	workDir     string
	content     string
	attachments string
}

type fakeDeliverer struct {
	mu    sync.Mutex
	calls []deliverCall
}

func (d *fakeDeliverer) Deliver(_ context.Context, workspaceID int64, workDir, content, attachments string) (bool, int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, deliverCall{workspaceID, workDir, content, attachments})
	return false, 0, nil
}

type permCall struct {
	reqID   int64
	allow   bool
	always  bool
	matcher bool
}

type fakePerm struct {
	mu    sync.Mutex
	calls []permCall
}

func (p *fakePerm) Decide(_ context.Context, requestID int64, d Decision) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, permCall{requestID, d.Allow, d.Always, d.Matcher != nil})
	return nil
}

type askUserCall struct {
	reqID  int64
	labels []string
}

type fakeAskUser struct {
	mu    sync.Mutex
	calls []askUserCall
	err   error
}

func (a *fakeAskUser) Decide(_ context.Context, requestID int64, d AskUserDecision) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	labels := []string{}
	if len(d.Answers) > 0 {
		labels = d.Answers[0].Labels
	}
	a.calls = append(a.calls, askUserCall{requestID, labels})
	return nil
}

// --- fixture ----------------------------------------------------------------

type imbotFixture struct {
	svc       *IMBotService
	q         *store.Queries
	db        *sql.DB
	adapter   *recordAdapter
	router    *fakeRouter
	deliverer *fakeDeliverer
	perm      *fakePerm
	askUser   *fakeAskUser
	projectID int64
	channelID int64
	wsID      int64
	issueID   int64
}

func newIMBotFixture(t *testing.T) *imbotFixture {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:?_foreign_keys=ON")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return seedIMBotFixture(t, db)
}

// seedIMBotFixture populates a fresh database (schema already applied by the
// caller) with the project/issue/workspace/channel the intake source tests share.
func seedIMBotFixture(t *testing.T, db *sql.DB) *imbotFixture {
	t.Helper()
	if _, err := db.Exec(store.Schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	store.Migrate(db)
	q := store.New(db)
	ctx := context.Background()

	proj, err := q.CreateProject(ctx, store.CreateProjectParams{Name: "工程项目", OwnerType: "user", OwnerID: 1})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	col, err := q.CreateColumn(ctx, store.CreateColumnParams{ProjectID: proj.ID, Name: "待办", Position: 0})
	if err != nil {
		t.Fatalf("column: %v", err)
	}
	issue, err := q.CreateIssue(ctx, store.CreateIssueParams{ColumnID: col.ID, Title: "现有任务", Position: 0})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	ws, err := q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		IssueID: sql.NullInt64{Int64: issue.ID, Valid: true},
		Name:    "ws", Path: "/tmp/ws-existing", Status: "running", OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("workspace: %v", err)
	}
	ch, err := q.CreateIMBotChannel(ctx, store.CreateIMBotChannelParams{
		OwnerType: "user", OwnerID: 1, ChannelType: "lark", Name: "bot", ConnectionMode: "stream",
		CredentialEnc: "", WebhookSecret: "", Status: "active",
	})
	if err != nil {
		t.Fatalf("channel: %v", err)
	}

	adapter := &recordAdapter{}
	svc := NewIMBotService(q, db, nil, nil, map[imbot.ChannelType]imbot.ChannelAdapter{imbot.ChannelLark: adapter})
	router := &fakeRouter{}
	deliverer := &fakeDeliverer{}
	perm := &fakePerm{}
	askUser := &fakeAskUser{}
	svc.SetInbound(deliverer, perm)
	svc.SetAskUserDecider(askUser)

	return &imbotFixture{
		svc: svc, q: q, db: db, adapter: adapter, router: router, deliverer: deliverer, perm: perm, askUser: askUser,
		projectID: proj.ID, channelID: ch.ID, wsID: ws.ID, issueID: issue.ID,
	}
}

// newWorkspace seeds an extra issue+workspace and returns their ids, used to
// give source tests distinct targets per thread.
func (f *imbotFixture) newWorkspace(t *testing.T, title, path string) (issueID, wsID int64) {
	t.Helper()
	ctx := context.Background()
	cols, _ := f.q.ListColumnsByProject(ctx, f.projectID)
	issue, err := f.q.CreateIssue(ctx, store.CreateIssueParams{ColumnID: cols[0].ID, Title: title, Position: 0})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	ws, err := f.q.CreateWorkspace(ctx, store.CreateWorkspaceParams{
		IssueID: sql.NullInt64{Int64: issue.ID, Valid: true}, Name: title, Path: path,
		Status: "running", OwnerType: "user", OwnerID: 1,
	})
	if err != nil {
		t.Fatalf("workspace: %v", err)
	}
	return issue.ID, ws.ID
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}
