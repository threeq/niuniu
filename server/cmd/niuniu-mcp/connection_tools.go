// connection_tools.go — the AGENT surface of the one-sentence connection flow.
//
// Tool surface:
//
//	propose_connection     — start a connection: create the candidate provider
//	                         draft + return the inline card with a one-time
//	                         credential link
//	get_connection_state   — poll whether the user has submitted the token and
//	                         approved the connection
//
// There is deliberately NO approve tool. The user clicks 允许并连接 on the card;
// the server exposes no agent route for that act.
//
// The old path asked the agent to choreograph draft_integration +
// request_credential_link + publish_provider + a project binding that had no MCP
// tool — that is what made a one-line request fail repeatedly. This tool exists
// so the simple path is ONE call, and the server owns the ordering:
//
//	credential -> org grant -> project binding -> publish/probe
package main

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const connectionResultCap = 16000

func registerConnectionTools(s *server.MCPServer, api *apiClient) {
	s.AddTool(
		mcp.NewTool("propose_connection",
			mcp.WithDescription("Connect an external HTTP service to this workspace in ONE step. "+
				"Returns a connection card the user completes with two actions: (1) open the one-time credential link "+
				"and paste the token, (2) click 允许并连接. The server then submits the credential, grants org usage "+
				"(admins only), binds the project, publishes the provider and runs the read-only probe — in that "+
				"order. Do NOT use draft_integration / request_credential_link / publish_provider for this simple "+
				"path.\n\n"+
				"Presets: service=tapd (personal access token, Bearer) or service=github. Any other HTTP API: "+
				"service=custom plus `name` and `provider` (same shape as draft_integration's provider payload: "+
				"{base_url, contract, credential_fields}). The contract must name a read-only verify_operation.\n\n"+
				"After the call, render the returned card fields faithfully and give the user the credential URL. "+
				"Never ask the user to paste the token into the chat. When the user says they are done, call "+
				"get_connection_state to check progress; do not call any publish tool yourself."),
			mcp.WithString("service", mcp.Description("Preset key: tapd | github | custom. For any other platform use custom."), mcp.Required()),
			mcp.WithString("name", mcp.Description("Provider name for a custom service (letters, digits, '-', '_', '.'). Required when service=custom.")),
			mcp.WithString("auth_mode", mcp.Description("Credential auth mode: bearer (default) | basic. Only used by presets/custom that declare one.")),
			mcp.WithObject("provider", mcp.Description("Custom provider payload (service=custom): {base_url, contract, credential_fields}. Same shape as draft_integration.")),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			serviceName, errRes := requireString(args, "service")
			if errRes != nil {
				return errRes, nil
			}
			payload := map[string]any{"service": serviceName}
			if v, ok := args["name"].(string); ok && v != "" {
				payload["name"] = v
			}
			if v, ok := args["auth_mode"].(string); ok && v != "" {
				payload["auth_mode"] = v
			}
			if v, ok := args["provider"]; ok && v != nil {
				payload["provider"] = v
			}
			data, err := api.post("/mcp/connections/start", payload)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(capConnectionResult(data)), nil
		},
	)

	s.AddTool(
		mcp.NewTool("get_connection_state",
			mcp.WithDescription("Check whether a proposed connection is ready: has the user submitted the token, "+
				"is the provider published, is the workspace project bound. Use this after the user says they filled "+
				"the token or clicked 允许并连接. connected=true means the service is ready to call."),
			mcp.WithString("provider", mcp.Description("Provider name from propose_connection."), mcp.Required()),
			mcp.WithString("alias", mcp.Description("Credential alias from propose_connection."), mcp.Required()),
		),
		func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.GetArguments()
			provider, errRes := requireString(args, "provider")
			if errRes != nil {
				return errRes, nil
			}
			alias, errRes := requireString(args, "alias")
			if errRes != nil {
				return errRes, nil
			}
			data, err := api.get("/mcp/connections/state?provider=" + url.QueryEscape(provider) + "&alias=" + url.QueryEscape(alias))
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(capConnectionResult(data)), nil
		},
	)
}

func capConnectionResult(data []byte) string {
	if len(data) <= connectionResultCap {
		return string(data)
	}
	raw := struct {
		Data json.RawMessage `json:"data"`
	}{}
	if err := json.Unmarshal(data, &raw); err == nil && len(raw.Data) > 0 {
		data = raw.Data
	}
	if len(data) > connectionResultCap {
		data = data[:connectionResultCap]
	}
	return string(data) + "\n…(truncated)"
}
