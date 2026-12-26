package main

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// appendQuery adds one query parameter to a path that may already carry a
// query string.
func appendQuery(path, key, value string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + url.QueryEscape(key) + "=" + url.QueryEscape(value)
}

func mcpManagementControlToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithString("source_type", mcp.Description("Optional origin hint (advisory only). The server classifies trust from its own workspace input-origin tracker; external content triggers owner approval.")),
		mcp.WithString("trigger_ref", mcp.Description("Optional trigger reference for audit/approval correlation")),
		mcp.WithNumber("approval_request_id", mcp.Description("Approval request id returned by a previous pending_approval response; retry the same action with it after owner approval")),
	}
}

// mcpControlArgs extracts the optional policy control fields (source_type,
// trigger_ref, approval_request_id) from tool arguments. They are advisory:
// the server classifies trust from its own workspace input-origin tracker.
func mcpControlArgs(args map[string]any) map[string]any {
	out := map[string]any{}
	if v, ok := args["source_type"].(string); ok && v != "" {
		out["source_type"] = v
	}
	if v, ok := args["trigger_ref"].(string); ok && v != "" {
		out["trigger_ref"] = v
	}
	if v, ok := args["approval_request_id"].(float64); ok && v > 0 {
		out["approval_request_id"] = int64(v)
	}
	return out
}

// withMCPControlQuery appends control fields from args to a GET/DELETE path.
func withMCPControlQuery(path string, args map[string]any) string {
	q := url.Values{}
	for k, v := range mcpControlArgs(args) {
		switch t := v.(type) {
		case string:
			q.Set(k, t)
		case int64:
			q.Set(k, strconv.FormatInt(t, 10))
		}
	}
	if enc := q.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}

func withMCPControl(payload map[string]any, args map[string]any) map[string]any {
	for k, v := range mcpControlArgs(args) {
		payload[k] = v
	}
	return payload
}

// optionalIDArg reads a positive numeric id argument, returning 0 when absent.
func optionalIDArg(args map[string]any, key string) int64 {
	if v, ok := args[key].(float64); ok && v > 0 {
		return int64(v)
	}
	return 0
}
