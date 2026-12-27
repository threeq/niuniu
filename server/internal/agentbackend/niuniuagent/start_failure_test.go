package niuniuagent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

const fakeACPEnv = "NIUNIU_AGENT_FAKE_ACP"

// TestMain lets the test binary double as a scripted ACP peer. A real
// niuniu-agent answers initialize, then rejects session/new when no model is
// configured — while staying alive until its stdin closes. Exec'ing this test
// binary reproduces that lifecycle without shipping a separate fake binary.
func TestMain(m *testing.M) {
	if v := os.Getenv(fakeACPEnv); v != "" {
		errMsg := ""
		if v == "config-error" {
			errMsg = fakeACPConfigError
		}
		runFakeACP(errMsg)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const fakeACPConfigError = "no model configured: pass -model or set the provider's *_MODEL env var"

func runFakeACP(sessionNewErr string) {
	in := bufio.NewReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &req) != nil || req.Method == "" {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}`+"\n", req.ID)
			_ = out.Flush()
		case "session/new":
			if sessionNewErr != "" {
				fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":%q}}`+"\n", req.ID, sessionNewErr)
				_ = out.Flush()
				// Stay alive briefly after replying so the host's process-wait
				// bookkeeping overlaps with Close(). A second cmd.Wait() used
				// to deadlock in exactly this window.
				time.Sleep(250 * time.Millisecond)
				return
			}
			fmt.Fprintf(out, `{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"fake-session"}}`+"\n", req.ID)
			_ = out.Flush()
		}
	}
}

// Regression: when session/new fails (e.g. no model/provider configured),
// Start must return the RPC error promptly. Previously Close issued a second
// cmd.Wait() on the same process, permanently wedging Start so no error event
// ever reached the user.
func TestStartSessionNewConfigErrorFailsPromptly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate test binary: %v", err)
	}

	for i := 0; i < 3; i++ {
		b := New(Options{
			Command:          exe,
			WorkDir:          t.TempDir(),
			Env:              []string{fakeACPEnv + "=config-error"},
			HandshakeTimeout: 5 * time.Second,
		})

		done := make(chan error, 1)
		go func() { done <- b.Start(context.Background()) }()

		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("iteration %d: Start succeeded, want session/new config error", i)
			}
			if !strings.Contains(err.Error(), fakeACPConfigError) {
				t.Fatalf("iteration %d: Start err = %v, want it to contain %q", i, err, fakeACPConfigError)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: Start hung after session/new returned a config error", i)
		}

		if !b.Dead() {
			t.Fatalf("iteration %d: backend should be dead after failed Start", i)
		}
		if got := b.SessionID(); got != "" {
			t.Fatalf("iteration %d: SessionID() = %q after failed Start, want empty", i, got)
		}
		closeDone := make(chan struct{})
		go func() {
			_ = b.Close(context.Background())
			_ = b.Close(context.Background())
			close(closeDone)
		}()
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: Close hung after failed Start", i)
		}
	}
}

// Start captures the session/new sessionId and exposes it through SessionID so
// the host can persist it; the id stays empty until session/new succeeds.
func TestSessionIDCapturedAfterStart(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate test binary: %v", err)
	}
	b := New(Options{
		Command:          exe,
		WorkDir:          t.TempDir(),
		Env:              []string{fakeACPEnv + "=success"},
		HandshakeTimeout: 5 * time.Second,
	})
	if got := b.SessionID(); got != "" {
		t.Fatalf("SessionID before Start = %q, want empty", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer b.Close(context.Background())
	if got := b.SessionID(); got != "fake-session" {
		t.Fatalf("SessionID = %q, want fake-session", got)
	}
}
