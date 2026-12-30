package runtimetest

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAgentDoneRaceAndBotContextCoalescing is the Docker-isolated runtime
// regression for task #32:
//  1. send the next message immediately when agent_done is observed (no
//     waitSessionIdle); the follow-up must run without being stranded in the
//     exiting loop's queue;
//  2. while the session is busy, multiple memory writes trigger multiple
//     RefreshBotContext calls — they must coalesce into a single
//     bot-context-update turn carrying the latest digest.
func TestAgentDoneRaceAndBotContextCoalescing(t *testing.T) {
	for _, cliType := range allCLITypes {
		cliType := cliType
		t.Run(cliType, func(t *testing.T) {
			runAgentDoneRaceCase(t, cliType)
		})
	}
}

func runAgentDoneRaceCase(t *testing.T, cliType string) {
	ctx := context.Background()
	env := newMatrixEnv(t, matrixOptions{extraEnv: map[string]string{"FAKECLI_SLOW_MS": "3000"}})

	providerID := int64(0)
	if cliType == "dsh" {
		p := env.createEnvProvider("dsh-race-provider", map[string]string{"openai": "http://127.0.0.1:9"}, "fake-model", "")
		providerID = p.ID
		t.Setenv("FAKECLI_DSH_ROUTE", fmt.Sprintf("niuniu-p%d", p.ID))
		t.Setenv("FAKECLI_DSH_MODEL", "fake-model")
	}

	bot := env.createBot(cliType, providerID)
	require.NotNil(t, bot.MainSessionID)
	mainID := *bot.MainSessionID
	mainWS, err := env.q.GetSession(ctx, mainID)
	require.NoError(t, err)

	ch := env.subscribeEvents()
	defer env.srv.EventBus().Unsubscribe(ch)

	// --- 1. Immediate send on agent_done, repeated cycles -------------------
	const raceCycles = 3
	env.sendMessage(mainID, fmt.Sprintf("RACE-0-%s", cliType))
	for i := 0; i < raceCycles; i++ {
		ev := env.waitEvent(ch, mainID, false, 30*time.Second)
		require.NotEmpty(t, ev.Content, "RACE-%d agent_done content must carry the reply", i)
		// Deliberately do NOT wait for session idle: send the next message at
		// the exact moment the terminal event is observed.
		env.sendMessage(mainID, fmt.Sprintf("RACE-%d-%s", i+1, cliType))
	}
	lastEv := env.waitEvent(ch, mainID, false, 30*time.Second)
	require.NotEmpty(t, lastEv.Content)
	env.waitSessionIdle(mainID)

	for i := 0; i <= raceCycles; i++ {
		marker := fmt.Sprintf("RACE-%d-%s", i, cliType)
		env.waitForRecord(10*time.Second, func(r fakeRecord) bool {
			return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) && strings.Contains(r.Text, marker)
		})
	}
	items, err := env.q.ListSessionSessionSessionQueueItems(ctx, mainID)
	require.NoError(t, err)
	assert.Empty(t, items, "no message may remain stranded in the queue after immediate sends")

	// --- 2. Busy-window memory writes coalesce into one update notice -------
	env.sendMessage(mainID, fmt.Sprintf("[[SLOW]] BUSY-TURN-%s", cliType))
	env.waitForRecord(10*time.Second, func(r fakeRecord) bool {
		return r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) &&
			strings.Contains(r.Text, fmt.Sprintf("[[SLOW]] BUSY-TURN-%s", cliType))
	})
	busyIdx := -1
	for i, r := range env.records() {
		if r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) &&
			strings.Contains(r.Text, fmt.Sprintf("[[SLOW]] BUSY-TURN-%s", cliType)) {
			busyIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, busyIdx, 0, "could not locate BUSY-TURN prompt index")

	// Three rapid memory writes while the SLOW turn is still running: each
	// triggers RefreshBotContext with a different digest.
	for i := 1; i <= 3; i++ {
		env.writeMemory(bot.ID, map[string]any{
			"scope": "bot", "kind": "note", "source_type": "manual",
			"content": fmt.Sprintf("COALESCE-%s-W%d smoke tests", cliType, i),
		})
	}
	memPath := filepath.Join(mainWS.Path, "MEMORY.md")
	env.waitForFileContent(memPath, fmt.Sprintf("COALESCE-%s-W3", cliType), 10*time.Second)

	// The queued notice turn carries the latest (W3) context and completes.
	env.waitPromptContains(mainWS.Path, fmt.Sprintf("COALESCE-%s-W3", cliType), 20*time.Second)
	env.waitEvent(ch, mainID, false, 30*time.Second)
	env.waitSessionIdle(mainID)

	records := env.records()
	updatePrompts := 0
	for i := busyIdx + 1; i < len(records); i++ {
		r := records[i]
		if r.Event == "prompt" && filepath.Clean(r.Cwd) == filepath.Clean(mainWS.Path) &&
			strings.Contains(r.Text, "<!-- niuniu:bot-context-update -->") {
			updatePrompts++
		}
	}
	assert.Equal(t, 1, updatePrompts, "multiple busy-window memory writes must coalesce into a single bot-context-update turn")
	items, err = env.q.ListSessionSessionSessionQueueItems(ctx, mainID)
	require.NoError(t, err)
	assert.Empty(t, items, "queue must be drained after the coalesced notice turn")
}
