package scheduler

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduler_BotAutomationCronAndOnce(t *testing.T) {
	s := New(nil, nil)

	var fired atomic.Int64
	fire := func() { fired.Add(1) }

	if err := s.RegisterBotAutomationCron(7, "0 9 * * *", fire); err != nil {
		t.Fatalf("RegisterBotAutomationCron: %v", err)
	}
	if _, ok := s.botAutoEntries[7]; !ok {
		t.Fatal("expected cron entry for automation 7")
	}
	if err := s.RegisterBotAutomationCron(7, "bad cron", fire); err == nil {
		t.Fatal("expected invalid cron expression to fail")
	}
	if _, ok := s.botAutoEntries[7]; ok {
		t.Fatal("failed re-register must leave no entry")
	}

	// Re-register then replace with a one-shot timer.
	if err := s.RegisterBotAutomationCron(7, "0 9 * * *", fire); err != nil {
		t.Fatalf("RegisterBotAutomationCron: %v", err)
	}
	s.ScheduleBotAutomationOnce(7, time.Now().Add(30*time.Millisecond), fire)
	if _, ok := s.botAutoEntries[7]; ok {
		t.Fatal("once schedule must replace the cron entry")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fired.Load() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fired.Load() != 1 {
		t.Fatalf("expected one-shot timer to fire once, got %d", fired.Load())
	}

	s.UnregisterBotAutomation(7)
	if _, ok := s.botAutoTimers[7]; ok {
		t.Fatal("expected timer removed after unregister")
	}
}
