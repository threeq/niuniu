// Command fake_dsh is a minimal stand-in for `dsh --profile acp` used by the
// dsh backend tests. It speaks the standard ACP surface over stdio
// (newline-framed JSON-RPC 2.0), so the backend is exercised against the real
// protocol shape rather than mocks of its own helpers.
//
// Shapes mirrored from design §3.1:
//   - initialize / authenticate / session/new / session/list / session/resume /
//     session/close / session/prompt are request→response
//   - session/update notifications use the flat discriminator
//   - session/request_permission is a REQUEST the client answers with
//     {"outcome":{"outcome":"selected","optionId":...}}
//   - the turn ends via the session/prompt RESPONSE carrying stopReason
//
// FAKEDSH_MODE selects a scenario so one binary covers several tests.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

var (
	out   = bufio.NewWriter(os.Stdout)
	outMu sync.Mutex
)

func emit(v any) {
	b, _ := json.Marshal(v)
	outMu.Lock()
	defer outMu.Unlock()
	out.Write(b)
	out.WriteByte('\n')
	out.Flush()
}

func result(id any, res any) {
	emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
}

func rpcErr(id any, code int, message string) {
	emit(map[string]any{"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message}})
}

func notify(method string, params any) {
	emit(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func update(sessionID string, upd map[string]any) {
	notify("session/update", map[string]any{"sessionId": sessionID, "update": upd})
}

func appendMarker(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(line + "\n")
}

var defaultConfigOptions = []any{
	map[string]any{
		"id":           "model",
		"name":         "Model",
		"category":     "model",
		"type":         "select",
		"currentValue": `["niuniu-p12","glm-5.1"]`,
		"options": []any{
			map[string]any{
				"group": "niuniu-p12", "name": "niuniu-p12",
				"options": []any{
					map[string]any{"value": `["niuniu-p12","glm-5.1"]`, "name": "GLM-5.1"},
				},
			},
			map[string]any{
				"group": "niuniu-p13", "name": "niuniu-p13",
				"options": []any{
					map[string]any{"value": `["niuniu-p13","glm-5.1"]`, "name": "GLM-5.1 (backup)"},
				},
			},
		},
	},
	reasoningEffortOption(),
}

func reasoningEffortOption() map[string]any {
	return map[string]any{
		"id":       "reasoning_effort",
		"name":     "Reasoning effort",
		"category": "model",
		"options": []any{
			map[string]any{"value": "off", "name": "Off"},
			map[string]any{"value": "low", "name": "Low"},
			map[string]any{"value": "high", "name": "High"},
			map[string]any{"value": "max", "name": "Max"},
		},
	}
}

// fakePatchEntry mirrors the home-level DSH patch layer niuniu generates.
type fakePatchEntry struct {
	ID     string `yaml:"id"`
	Name   string `yaml:"name"`
	Config struct {
		Providers map[string]struct {
			Models []struct {
				ID string `yaml:"id"`
			} `yaml:"models"`
		} `yaml:"providers"`
		Models []struct {
			ID string `yaml:"id"`
		} `yaml:"models"`
	} `yaml:"config"`
}

// modelConfigOptions mirrors the model options a real DSH session offers for
// the generated home patch. Reading $DSH_HOME/cordis.patch.yml keeps the fake
// honest about BOTH halves of the contract: the provider patch must be inside
// DSH_HOME, and the host must switch to one of the advertised pairs. Backend
// unit tests that spawn the fake without a generated home fall back to the
// static pair.
func modelConfigOptions() []any {
	if home := os.Getenv("DSH_HOME"); home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, "cordis.patch.yml")); err == nil {
			var entries []fakePatchEntry
			if yaml.Unmarshal(raw, &entries) == nil {
				models := map[string][]string{}
				for _, entry := range entries {
					if entry.ID == "llm-deepseek" ||
						entry.Name == "@deepseek-ai/dsh-llm-deepseek-api-key" {
						route := "deepseek-official"
						for _, m := range entry.Config.Models {
							models[route] = append(models[route], m.ID)
						}
						continue
					}
					for name, p := range entry.Config.Providers {
						for _, m := range p.Models {
							models[name] = append(models[name], m.ID)
						}
					}
				}
				providers := make([]string, 0, len(models))
				for name, ids := range models {
					if len(ids) > 0 {
						providers = append(providers, name)
					}
				}
				sort.Strings(providers)
				options := make([]any, 0)
				for _, name := range providers {
					for _, modelID := range models[name] {
						value, _ := json.Marshal([]string{name, modelID})
						options = append(options, map[string]any{
							"value": string(value),
							"name":  modelID,
						})
					}
				}
				if len(options) > 0 {
					groups := make([]any, 0, len(providers))
					currentValue := ""
					for _, name := range providers {
						entries := make([]any, 0, len(models[name]))
						for _, modelID := range models[name] {
							value, _ := json.Marshal([]string{name, modelID})
							if currentValue == "" {
								currentValue = string(value)
							}
							entries = append(entries, map[string]any{
								"value": string(value),
								"name":  modelID,
							})
						}
						groups = append(groups, map[string]any{
							"group":   name,
							"name":    name,
							"options": entries,
						})
					}
					return []any{
						map[string]any{
							"id":           "model",
							"name":         "Model",
							"category":     "model",
							"type":         "select",
							"currentValue": currentValue,
							"options":      groups,
						},
						reasoningEffortOption(),
					}
				}
			}
		}
	}
	return defaultConfigOptions
}

func main() {
	mode := os.Getenv("FAKEDSH_MODE")
	mcpMarker := os.Getenv("FAKEDSH_MCP_MARKER")
	promptMarker := os.Getenv("FAKEDSH_PROMPT_MARKER")
	closeMarker := os.Getenv("FAKEDSH_CLOSE_MARKER")
	argsMarker := os.Getenv("FAKEDSH_ARGS_MARKER")
	configMarker := os.Getenv("FAKEDSH_CONFIG_MARKER")
	appendMarker(argsMarker, strings.Join(os.Args[1:], " "))

	switch mode {
	case "crash-with-stderr":
		fmt.Fprintln(os.Stderr, "fake dsh: unsupported Node.js version v20")
		os.Exit(1)
	case "crash-silent":
		// Mirrors a dsh runtime that exits before answering initialize without
		// writing anything (e.g. an unsupported Node.js on PATH).
		os.Exit(0)
	}

	// permDecision receives the client's answer to session/request_permission.
	permDecision := make(chan string, 1)
	cancelCh := make(chan struct{}, 1)
	sessionID := "sess-fake-1"

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     any             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}

		// A response from the client (id + result, no method): the only one we
		// await is the permission decision.
		if msg.Method == "" && msg.Result != nil {
			var r struct {
				Outcome struct {
					Outcome  string `json:"outcome"`
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			}
			if json.Unmarshal(msg.Result, &r) == nil {
				select {
				case permDecision <- r.Outcome.Outcome + ":" + r.Outcome.OptionID:
				default:
				}
			}
			continue
		}

		switch msg.Method {
		case "initialize":
			result(msg.ID, map[string]any{
				"protocolVersion": 1,
				"authMethods":     []any{map[string]any{"id": "dsh"}},
				"sessionCapabilities": map[string]any{
					"list": true, "resume": true, "close": true,
				},
			})

		case "authenticate":
			if mode == "auth-error" {
				rpcErr(msg.ID, -32000, "already authenticated")
				continue
			}
			// no-op in DSH
			result(msg.ID, map[string]any{})

		case "session/new":
			if mode == "session-error" {
				rpcErr(msg.ID, -32001, "no credential configured")
				continue
			}
			var p struct {
				Cwd        string           `json:"cwd"`
				McpServers []map[string]any `json:"mcpServers"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			names := []string{}
			for _, s := range p.McpServers {
				if n, ok := s["name"].(string); ok {
					names = append(names, n)
				}
			}
			appendMarker(mcpMarker, strings.Join(names, ","))
			if mode == "mcp-error" && len(names) > 0 {
				rpcErr(msg.ID, -32002, "mcp server failed to start")
				continue
			}
			result(msg.ID, map[string]any{
				"sessionId":     sessionID,
				"configOptions": modelConfigOptions(),
			})

		case "session/list":
			// cwd-mismatch: the stored session belongs to another directory, so
			// the backend must refuse to resume it.
			if mode == "cwd-mismatch" {
				result(msg.ID, map[string]any{
					"sessions": []any{map[string]any{
						"sessionId": "sess-resume",
						"cwd":       "/somewhere/else",
					}},
				})
				continue
			}
			var p struct {
				Cwd string `json:"cwd"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			result(msg.ID, map[string]any{
				"sessions": []any{map[string]any{
					"sessionId": "sess-resume",
					"cwd":       p.Cwd,
				}},
			})

		case "session/resume":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			result(msg.ID, map[string]any{
				"sessionId":     p.SessionID,
				"configOptions": modelConfigOptions(),
			})

		case "session/close":
			appendMarker(closeMarker, "closed")
			result(msg.ID, map[string]any{})

		case "session/set_config_option":
			var p struct {
				SessionID string `json:"sessionId"`
				ConfigID  string `json:"configId"`
				Value     string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			switch mode {
			case "set-config-error":
				rpcErr(msg.ID, -32002, "model not available")
				continue
			case "set-config-silent":
				// Deliberately never answer: the host must time out rather
				// than assume success.
				continue
			}
			appendMarker(configMarker, p.ConfigID+"="+p.Value)
			// Real DSH refreshes the option list after a switch.
			notify("config_option_update", map[string]any{
				"sessionId":     p.SessionID,
				"configOptions": modelConfigOptions(),
			})
			result(msg.ID, map[string]any{"configOptions": modelConfigOptions()})

		case "session/prompt":
			var p struct {
				Prompt []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			for _, b := range p.Prompt {
				if b.Type == "text" || b.Text != "" {
					appendMarker(promptMarker, b.Text)
				}
			}
			go runTurn(msg.ID, sessionID, mode, permDecision, cancelCh)

		case "session/cancel":
			select {
			case cancelCh <- struct{}{}:
			default:
			}
		}
	}
}

func runTurn(id any, sessionID, mode string, permDecision chan string, cancelCh chan struct{}) {
	switch mode {
	case "thinking":
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "pondering"},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "thoughtful answer"},
		})
		result(id, map[string]any{"stopReason": "end_turn"})

	case "tools":
		update(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc-1",
			"title":         "Read",
			"kind":          "read",
			"status":        "pending",
			"rawInput":      map[string]any{"path": "README.md"},
		})
		// A non-terminal update must NOT produce a tool_result.
		update(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc-1",
			"status":        "in_progress",
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc-1",
			"status":        "completed",
			"rawOutput":     map[string]any{"content": "file body"},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "done"},
		})
		result(id, map[string]any{"stopReason": "end_turn"})

	case "rich":
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "reasoning"},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "usage_update",
			"used":          1200,
			"size":          128000,
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc-2",
			"title":         "Grep",
			"kind":          "search",
			"status":        "pending",
			"rawInput":      map[string]any{"pattern": "acp"},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "tc-2",
			"status":        "completed",
			"rawOutput":     map[string]any{"matches": 2},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "rich answer"},
		})
		result(id, map[string]any{"stopReason": "end_turn"})

	case "permission":
		emit(map[string]any{
			"jsonrpc": "2.0",
			"id":      9100,
			"method":  "session/request_permission",
			"params": map[string]any{
				"sessionId": sessionID,
				"toolCall": map[string]any{
					"toolCallId": "tc-perm",
					"title":      "rm -rf /tmp/x",
					"kind":       "execute",
					"rawInput":   map[string]any{"command": "rm -rf /tmp/x"},
				},
				"options": []any{
					map[string]any{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
					map[string]any{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
				},
			},
		})
		decision := <-permDecision
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "decision=" + decision},
		})
		result(id, map[string]any{"stopReason": "end_turn"})

	case "cancel":
		<-cancelCh
		result(id, map[string]any{"stopReason": "cancelled"})

	case "refusal":
		result(id, map[string]any{"stopReason": "refusal"})

	case "prompt-error":
		rpcErr(id, -32000, "provider rate limited")

	default: // "text-only"
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "hello "},
		})
		update(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "world"},
		})
		result(id, map[string]any{"stopReason": "end_turn"})
	}
}
