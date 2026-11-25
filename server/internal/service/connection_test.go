// Connection pipeline tests: the ordering that used to be the agent's job is
// now server-owned, so this pins credential -> grant -> binding -> publish, the
// rollback of a failed probe, and the org-admin boundary.
package service_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/dataconn"
	"github.com/niuniu-dev/niuniu/internal/integration"
	"github.com/niuniu-dev/niuniu/internal/integration/crypto"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	niutest "github.com/niuniu-dev/niuniu/internal/testing"
)

type connectionEnv struct {
	env       *niutest.IsolationEnv
	svc       *service.ConnectionService
	providers *service.ExternalProviderService
	creds     *service.ExternalCredentialService
	sources   *service.ExternalSourceService
	onboard   *service.CredentialOnboardingService
	policy    *service.CredentialUsagePolicyService
	verifier  *fakeVerifier
}

func newConnectionEnv(t *testing.T) *connectionEnv {
	t.Helper()
	env := niutest.NewIsolationEnv(t)
	kr, err := crypto.LoadOrCreate(env.TempPath(t, "integration_secret"))
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	q := env.Queries()
	provSvc := service.NewExternalProviderService(q, env.DB)
	credSvc := service.NewExternalCredentialService(q, env.DB, kr, integration.NewRegistry())
	authz := service.NewAuthz(q, env.DB)
	policy := service.NewCredentialUsagePolicyService(q, env.DB, credSvc, authz)
	sourceSvc := service.NewExternalSourceService(q, env.DB, credSvc, integration.NewRegistry(), authz, policy)
	dsSvc := service.NewDataSourceService(q, env.DB, kr, dataconn.NewRegistry())
	health := service.NewIntegrationHealthService(q, env.DB, provSvc, nil, dsSvc,
		service.IntegrationHealthConfig{Enabled: false, FailureThreshold: 3})
	drafts := service.NewIntegrationDraftService(q, provSvc, dsSvc, nil, health)
	fv := &fakeVerifier{ok: true}
	drafts.SetVerifier(fv)
	onboard := service.NewCredentialOnboardingService(q, credSvc, dsSvc)
	svc := service.NewConnectionService(q, env.DB, provSvc, credSvc, sourceSvc, drafts, onboard, nil, authz, policy)
	return &connectionEnv{
		env: env, svc: svc, providers: provSvc, creds: credSvc,
		sources: sourceSvc, onboard: onboard, policy: policy, verifier: fv,
	}
}

var connectionProjectSeq atomic.Int64

func (e *connectionEnv) project(t *testing.T, ownerType string, ownerID int64) store.Project {
	t.Helper()
	name := fmt.Sprintf("conn-project-%d", connectionProjectSeq.Add(1))
	p, err := e.env.Queries().CreateProject(context.Background(), store.CreateProjectParams{
		Name: name, OwnerType: ownerType, OwnerID: ownerID,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return p
}

func (e *connectionEnv) submit(t *testing.T, start *service.ConnectionStartResult) int64 {
	t.Helper()
	raw := strings.TrimPrefix(start.CredentialURL, "/credential/")
	if raw == "" || raw == start.CredentialURL {
		t.Fatalf("start returned no credential link: %q", start.CredentialURL)
	}
	res, err := e.onboard.Submit(context.Background(), raw, map[string]any{"token": "secret-token"})
	if err != nil {
		t.Fatalf("submit credential: %v", err)
	}
	return res.CredentialID
}

// TestConnectionFlow_Personal: start -> token -> approve publishes the TAPD
// preset, binds the project and enables the provider; approving before the
// token arrives is a clear, non-fatal state.
func TestConnectionFlow_Personal(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	p := e.project(t, "user", e.env.UserA)

	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserA, ProjectID: p.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if start.NeedsAdmin || start.DraftID == 0 || start.Alias == "" {
		t.Fatalf("unexpected start result: %+v", start)
	}
	if start.Provider != "tapd_personal" {
		t.Fatalf("TAPD preset must use the Bearer provider, got %q", start.Provider)
	}

	early, err := e.svc.Approve(ctx, service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: p.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	})
	if err != nil {
		t.Fatalf("approve without credential: %v", err)
	}
	if early.Connected {
		t.Fatal("approve must not connect before the token is submitted")
	}

	e.submit(t, start)

	res, err := e.svc.Approve(ctx, service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: p.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !res.Connected {
		t.Fatalf("expected connected, got %+v", res)
	}
	bindings, err := e.sources.List(ctx, p.ID)
	if err != nil {
		t.Fatalf("list sources: %v", err)
	}
	if len(bindings) != 1 || string(bindings[0].Provider) != "tapd_personal" || bindings[0].SourceKey != start.Alias {
		t.Fatalf("expected one tapd_personal binding keyed by alias, got %+v", bindings)
	}
	prov, err := e.providers.GetByName(ctx, "tapd_personal")
	if err != nil || !prov.Enabled {
		t.Fatalf("provider must be published and enabled: %v %+v", err, prov)
	}
}

// TestConnectionFlow_OrgAdminGrantsAutomatically: an org admin's approval
// writes the project usage grant that used to dead-end with
// "org credential not authorized for this scope".
func TestConnectionFlow_OrgAdminGrantsAutomatically(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	p := e.project(t, "org", e.env.OrgA)

	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserA, ProjectID: p.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	credID := e.submit(t, start)

	allowed, err := e.policy.IsProjectAuthorized(ctx, credID, p.ID)
	if err != nil || allowed {
		t.Fatalf("org credential must start unauthorized (allowed=%v err=%v)", allowed, err)
	}

	res, err := e.svc.Approve(ctx, service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: p.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	})
	if err != nil || !res.Connected {
		t.Fatalf("admin approve must connect: %+v err=%v", res, err)
	}
	allowed, err = e.policy.IsProjectAuthorized(ctx, credID, p.ID)
	if err != nil || !allowed {
		t.Fatalf("admin approval must grant the project scope (allowed=%v err=%v)", allowed, err)
	}
}

// TestConnectionFlow_OrgMemberNeedsAdmin: a regular member cannot mint a
// team-visible credential; the card gets a "needs admin" result, not an error.
func TestConnectionFlow_OrgMemberNeedsAdmin(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	if _, err := e.env.DB.ExecContext(ctx,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (?, ?, 'member')`,
		e.env.OrgA, e.env.UserB); err != nil {
		t.Fatalf("add member: %v", err)
	}
	p := e.project(t, "org", e.env.OrgA)

	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserB, ProjectID: p.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !start.NeedsAdmin {
		t.Fatalf("a non-admin must get the needs-admin state, got %+v", start)
	}
	if start.CredentialURL != "" || start.DraftID != 0 {
		t.Fatalf("a non-admin start must not create a link or draft: %+v", start)
	}
}

// TestConnectionFlow_ProbeFailureRollsBackBinding: when publishing fails after
// the probe was set up, the binding created by this attempt is removed so a
// failed connection leaves nothing behind.
func TestConnectionFlow_ProbeFailureRollsBackBinding(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	p := e.project(t, "user", e.env.UserA)

	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserA, ProjectID: p.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	e.submit(t, start)
	e.verifier.set(false, "token rejected by upstream")

	res, err := e.svc.Approve(ctx, service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: p.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if res.Connected {
		t.Fatalf("a failed probe must not report connected: %+v", res)
	}
	bindings, err := e.sources.List(ctx, p.ID)
	if err != nil {
		t.Fatalf("list sources: %v", err)
	}
	if len(bindings) != 0 {
		t.Fatalf("a failed probe must roll the new binding back, got %+v", bindings)
	}
	if _, err := e.providers.GetByName(ctx, "tapd_personal"); err == nil {
		t.Fatal("a failed first publish must not leave the provider behind")
	}
}

// TestConnectionFlow_HTTPProbeEndToEnd is the 1078 scenario with a stand-in
// TAPD upstream: a workspace connection publishes and probes through the
// project binding (not a personal-credential fallback), with the submitted
// Bearer token actually injected at egress.
func TestConnectionFlow_HTTPProbeEndToEnd(t *testing.T) {
	prev := service.KBAllowLocalSources()
	service.SetKBAllowLocalSources(true)
	t.Cleanup(func() { service.SetKBAllowLocalSources(prev) })

	var hits int32
	var gotAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		gotAuth.Store(r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer e2e-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":1}`))
	}))
	defer upstream.Close()

	env := niutest.NewIsolationEnv(t)
	kr, err := crypto.LoadOrCreate(env.TempPath(t, "integration_secret"))
	if err != nil {
		t.Fatalf("keyring: %v", err)
	}
	q := env.Queries()
	provSvc := service.NewExternalProviderService(q, env.DB)
	credSvc := service.NewExternalCredentialService(q, env.DB, kr, integration.NewRegistry())
	authz := service.NewAuthz(q, env.DB)
	policy := service.NewCredentialUsagePolicyService(q, env.DB, credSvc, authz)
	sourceSvc := service.NewExternalSourceService(q, env.DB, credSvc, integration.NewRegistry(), authz, policy)
	dsSvc := service.NewDataSourceService(q, env.DB, kr, dataconn.NewRegistry())
	health := service.NewIntegrationHealthService(q, env.DB, provSvc, nil, dsSvc,
		service.IntegrationHealthConfig{Enabled: false, FailureThreshold: 3})
	proxy := service.NewExternalProxyService(q, env.DB, provSvc, credSvc, authz, policy)
	drafts := service.NewIntegrationDraftService(q, provSvc, dsSvc, proxy, health)
	onboard := service.NewCredentialOnboardingService(q, credSvc, dsSvc)
	conn := service.NewConnectionService(q, env.DB, provSvc, credSvc, sourceSvc, drafts, onboard, proxy, authz, policy)

	ctx := context.Background()
	project, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "e2e", OwnerType: "user", OwnerID: env.UserA,
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	mustExec := func(query string, args ...any) int64 {
		t.Helper()
		res, err := env.DB.ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	columnID := mustExec(`INSERT INTO columns (project_id, name) VALUES (?, 'todo')`, project.ID)
	issueID := mustExec(`INSERT INTO issues (column_id, title) VALUES (?, 'conn')`, columnID)
	wsID := mustExec(`INSERT INTO workspaces (issue_id, path, owner_type, owner_id, created_by)
		VALUES (?, '/tmp/conn-ws', 'user', ?, ?)`, issueID, env.UserA, env.UserA)

	contract := &service.ProviderContract{
		SchemaVersion: service.ContractSchemaVersion,
		Provider:      "fake-tapd",
		BaseURL:       upstream.URL,
		Auth: &service.ContractAuth{
			Strategy: "bearer", Header: "Authorization", Prefix: "Bearer ",
		},
		VerifyOperation: "testAuth",
		Operations: []service.ContractOperation{
			{Name: "testAuth", Method: "GET", Path: "/quickstart/testauth", ReadOnly: true},
		},
	}
	start, err := conn.Start(ctx, service.ConnectionStartInput{
		UserID: env.UserA, WorkspaceID: wsID, Service: "custom", CustomName: "fake-tapd",
		Custom: &service.ProviderDraftPayload{
			BaseURL:  upstream.URL,
			Contract: contract,
			CredentialFields: []service.DraftCredential{
				{Name: "token", Location: "header", Required: true},
			},
		},
		AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	raw := strings.TrimPrefix(start.CredentialURL, "/credential/")
	if _, err := onboard.Submit(ctx, raw, map[string]any{"token": "e2e-token"}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	res, err := conn.Approve(ctx, service.ConnectionApproveInput{
		UserID: env.UserA, WorkspaceID: wsID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if !res.Connected {
		t.Fatalf("expected connected, got %+v", res)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("the probe must reach the upstream exactly once, got %d", hits)
	}
	if got, _ := gotAuth.Load().(string); got != "Bearer e2e-token" {
		t.Fatalf("the submitted token must be injected as a Bearer header, got %q", got)
	}
}

// TestConnectionManagement_Authorization pins the cross-project / cross-owner
// boundaries on the management actions: a write grant on one project cannot
// delete another project's binding, personal credentials bind only for their
// owner, and a rotate link cannot be anchored to a foreign project.
func TestConnectionManagement_Authorization(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	projectA := e.project(t, "user", e.env.UserA)
	projectB := e.project(t, "user", e.env.UserA)
	projectOfB := e.project(t, "user", e.env.UserB)

	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserA, ProjectID: projectA.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	credID := e.submit(t, start)
	if _, err := e.svc.Approve(ctx, service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: projectA.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	}); err != nil {
		t.Fatalf("approve: %v", err)
	}
	bindings, err := e.sources.List(ctx, projectA.ID)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("expected one binding: %+v err=%v", bindings, err)
	}
	sourceID := bindings[0].ID

	if err := e.svc.Unbind(ctx, e.env.UserA, projectB.ID, sourceID); !errors.Is(err, service.ErrConnectionNotFound) {
		t.Fatalf("cross-project unbind must be refused, got %v", err)
	}
	if left, _ := e.sources.List(ctx, projectA.ID); len(left) != 1 {
		t.Fatal("a refused unbind must not delete the binding")
	}

	if _, err := e.svc.Rotate(ctx, e.env.UserA, credID, projectOfB.ID); !errors.Is(err, service.ErrConnectionNotFound) {
		t.Fatalf("rotate anchored to another user's project must be refused, got %v", err)
	}

	foreign, err := e.creds.Create(ctx, service.ExternalCredentialUpsertInput{
		OwnerType: "user", OwnerID: e.env.UserB, UserID: e.env.UserB,
		Provider: "tapd_personal", Alias: "b-own",
		RawConfig: map[string]any{"token": "b"},
	})
	if err != nil {
		t.Fatalf("create foreign credential: %v", err)
	}
	if _, err := e.svc.Bind(ctx, e.env.UserA, foreign.ID, projectA.ID); !errors.Is(err, service.ErrConnectionNotFound) {
		t.Fatalf("binding another user's credential must be refused, got %v", err)
	}

	if err := e.svc.Unbind(ctx, e.env.UserA, projectA.ID, sourceID); err != nil {
		t.Fatalf("the owner's own unbind must succeed: %v", err)
	}
}

// TestConnectionFlow_StartIsIdempotentViaApproval: approving twice (double
// click) stays connected and does not create a second binding.
func TestConnectionFlow_ApproveTwiceIsStable(t *testing.T) {
	e := newConnectionEnv(t)
	ctx := context.Background()
	p := e.project(t, "user", e.env.UserA)
	start, err := e.svc.Start(ctx, service.ConnectionStartInput{
		UserID: e.env.UserA, ProjectID: p.ID, Service: "tapd", AgentAuthored: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	e.submit(t, start)
	in := service.ConnectionApproveInput{
		UserID: e.env.UserA, ProjectID: p.ID,
		Provider: start.Provider, Alias: start.Alias, DraftID: start.DraftID,
	}
	for i := 0; i < 2; i++ {
		res, err := e.svc.Approve(ctx, in)
		if err != nil || !res.Connected {
			t.Fatalf("approve #%d: %+v err=%v", i+1, res, err)
		}
	}
	bindings, err := e.sources.List(ctx, p.ID)
	if err != nil {
		t.Fatalf("list sources: %v", err)
	}
	if len(bindings) != 1 {
		t.Fatalf("double approve must not duplicate the binding: %+v", bindings)
	}
}
