package scheduler

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
)

func TestRuntimeRegistrationQueries(t *testing.T) {
	s, q, wsID := newSchedulerForTest(t)

	sched, err := q.CreateSessionSchedule(context.Background(), store.CreateSessionScheduleParams{
		SessionID:    wsID,
		Name:           "runtime-check",
		DefaultMessage: "hi",
		ScheduleType:   "cron",
		CronExpr:       "0 9 * * *",
		ActionKind:     "agent_message",
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	if s.IsWorkspaceScheduleRegistered(sched.ID) {
		t.Fatal("schedule must not be registered before Register")
	}
	if err := s.Register(sched); err != nil {
		t.Fatalf("register schedule: %v", err)
	}
	if !s.IsWorkspaceScheduleRegistered(sched.ID) {
		t.Fatal("schedule must be registered after Register")
	}
	s.Unregister(sched.ID)
	if s.IsWorkspaceScheduleRegistered(sched.ID) {
		t.Fatal("schedule must not be registered after Unregister")
	}

	if s.IsBotAutomationRegistered(77) {
		t.Fatal("automation must not be registered initially")
	}
	if err := s.RegisterBotAutomationCron(77, "0 9 * * *", func() {}); err != nil {
		t.Fatalf("register automation: %v", err)
	}
	if !s.IsBotAutomationRegistered(77) {
		t.Fatal("automation must be registered")
	}
	s.UnregisterBotAutomation(77)
	if s.IsBotAutomationRegistered(77) {
		t.Fatal("automation must not be registered after unregister")
	}

	if s.IsSystemJobRegistered("health_sweep") {
		t.Fatal("health sweep must not be registered initially")
	}
	s.RegisterHealthSweep("0 * * * *", func(context.Context) {})
	if !s.IsSystemJobRegistered("health_sweep") {
		t.Fatal("health sweep must be registered")
	}
	if s.IsSystemJobRegistered("github_poll") || s.IsSystemJobRegistered("email_poll") || s.IsSystemJobRegistered("unknown") {
		t.Fatal("unexpected system job reported registered")
	}
}
