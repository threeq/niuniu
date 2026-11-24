// Connection pipeline tests: the ordering that used to be the agent's job is
// now server-owned, so this pins credential -> grant -> binding -> publish, the
// rollback of a failed probe, and the org-admin boundary.
package service_test

import (
	"context"
	"strings"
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

func (e *connectionEnv) project(t *testing.T, ownerType string, ownerID int64) store.Project {
	t.Helper()
	p, err := e.env.Queries().CreateProject(context.Background(), store.CreateProjectParams{
		Name: "conn-project", OwnerType: ownerType, OwnerID: ownerID,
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
