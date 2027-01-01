package node

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/niuniu-dev/niuniu/internal/terminal"
)

type execTerminal struct {
	id        string
	sessionID int64
	pty       *terminal.PTYProcess
	closeOnce sync.Once
}

func (t *execTerminal) close() {
	t.closeOnce.Do(func() {
		if t.pty != nil {
			_ = t.pty.Close()
		}
	})
}

func (e *Executor) handleTermOpen(p *TermOpenPayload) {
	if p == nil || strings.TrimSpace(p.TermID) == "" {
		return
	}
	e.mu.Lock()
	if _, exists := e.terms[p.TermID]; exists {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()

	dir, err := e.resolveTermWorkspaceDir(p)
	if err != nil {
		_ = e.sendFrame(FrameTermExit, TermExitPayload{TermID: p.TermID, Error: err.Error()})
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		_ = e.sendFrame(FrameTermExit, TermExitPayload{TermID: p.TermID, Error: err.Error()})
		return
	}
	shell := strings.TrimSpace(p.Env["SHELL"])
	if shell == "" {
		shell = os.Getenv("SHELL")
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	env := make([]string, 0, len(p.Env))
	keys := make([]string, 0, len(p.Env))
	for k := range p.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "" || k == "SHELL" {
			continue
		}
		env = append(env, k+"="+p.Env[k])
	}
	proc, err := terminal.NewPTYProcess(shell, []string{"-l"}, dir, env)
	if err != nil {
		_ = e.sendFrame(FrameTermExit, TermExitPayload{TermID: p.TermID, Error: err.Error()})
		return
	}
	term := &execTerminal{id: p.TermID, sessionID: p.SessionID, pty: proc}
	e.mu.Lock()
	e.terms[p.TermID] = term
	e.mu.Unlock()
	if p.Rows > 0 && p.Cols > 0 {
		_ = proc.Resize(p.Rows, p.Cols)
	}
	go e.pumpTerminal(term)
}

func (e *Executor) pumpTerminal(term *execTerminal) {
	buf := make([]byte, 4096)
	for {
		n, err := term.pty.Read(buf)
		if n > 0 {
			if serr := e.sendFrame(FrameTermOutput, TermOutputPayload{
				TermID: term.id,
				Data:   base64.StdEncoding.EncodeToString(buf[:n]),
			}); serr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	e.mu.Lock()
	if cur, ok := e.terms[term.id]; ok && cur == term {
		delete(e.terms, term.id)
	}
	e.mu.Unlock()
	term.close()
	_ = e.sendFrame(FrameTermExit, TermExitPayload{TermID: term.id})
}

func (e *Executor) handleTermInput(p *TermInputPayload) {
	if p == nil {
		return
	}
	e.mu.Lock()
	term := e.terms[p.TermID]
	e.mu.Unlock()
	if term == nil {
		return
	}
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		return
	}
	if _, err := term.pty.Write(data); err != nil {
		slog.Warn("node terminal: write failed", "term_id", p.TermID, "error", err)
	}
}

func (e *Executor) handleTermResize(p *TermResizePayload) {
	if p == nil {
		return
	}
	e.mu.Lock()
	term := e.terms[p.TermID]
	e.mu.Unlock()
	if term == nil {
		return
	}
	if p.Rows > 0 && p.Cols > 0 {
		_ = term.pty.Resize(p.Rows, p.Cols)
	}
}

func (e *Executor) handleTermClose(p *TermClosePayload) {
	if p == nil {
		return
	}
	e.mu.Lock()
	term := e.terms[p.TermID]
	delete(e.terms, p.TermID)
	e.mu.Unlock()
	if term != nil {
		term.close()
	}
}

func (e *Executor) closeTerminals() {
	e.mu.Lock()
	terms := make([]*execTerminal, 0, len(e.terms))
	for id, t := range e.terms {
		terms = append(terms, t)
		delete(e.terms, id)
	}
	e.mu.Unlock()
	for _, t := range terms {
		t.close()
	}
}

func (e *Executor) resolveTermWorkspaceDir(p *TermOpenPayload) (string, error) {
	rel := strings.TrimSpace(p.WorkspaceDir)
	if rel == "" {
		owner := fmt.Sprintf("%s-%d", safeSegment(p.OwnerType), p.OwnerID)
		rel = filepath.Join(owner, fmt.Sprintf("session-%d", p.SessionID))
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", fmt.Errorf("term_open: unsafe workspace_dir %q", p.WorkspaceDir)
	}
	dir := filepath.Join(e.workspaceRoot, clean)
	if !strings.HasPrefix(dir, filepath.Clean(e.workspaceRoot)+string(os.PathSeparator)) {
		return "", fmt.Errorf("term_open: workspace_dir escapes root")
	}
	return dir, nil
}
