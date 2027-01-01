package service

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/store"
)

// Node selection reason codes recorded on every task's execution_node metadata.
const (
	NodeSelectReasonBotLocal       = "bot_local"
	NodeSelectReasonBotNode        = "bot_node"
	NodeSelectReasonUpstreamNode   = "upstream_node"
	NodeSelectReasonOwnerPool      = "owner_pool"
	NodeSelectReasonNoLocalNodeCap = "local_node_capability_unsupported"
)

// NodeSelectionError is returned when no online node can execute a task. It
// carries the per-candidate rejection reasons so callers (API/UI, main
// conversation) can explain why instead of silently falling back to local.
type NodeSelectionError struct {
	Owner  OwnerRef
	Detail []NodeRejection
}

// NodeRejection explains why one candidate node was not eligible.
type NodeRejection struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
	Local    bool   `json:"local,omitempty"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}

func (e *NodeSelectionError) Error() string {
	if e == nil {
		return "no eligible execution node"
	}
	if len(e.Detail) == 0 {
		return "no eligible execution node for owner"
	}
	parts := make([]string, 0, len(e.Detail))
	for _, r := range e.Detail {
		name := r.NodeName
		if name == "" {
			if r.Local {
				name = "local"
			} else {
				name = fmt.Sprintf("node#%d", r.NodeID)
			}
		}
		msg := name + ": " + r.Reason
		if r.Detail != "" {
			msg += " (" + r.Detail + ")"
		}
		parts = append(parts, msg)
	}
	return "no eligible execution node: " + strings.Join(parts, "; ")
}

// Unwrap allows errors.Is(err, ErrNoEligibleExecutionNode).
func (e *NodeSelectionError) Unwrap() error { return ErrNoEligibleExecutionNode }

// nodeCapabilitiesExt decodes node.Capabilities plus the optional scheduling
// extensions the node may report inside the same capabilities JSON (labels,
// CLI login state, reachable repositories). Personal and team nodes share the
// same shape.
type nodeCapabilitiesExt struct {
	OS             string          `json:"os"`
	Arch           string          `json:"arch"`
	Version        string          `json:"version"`
	CLIs           []nodeCLIInfoExt `json:"clis"`
	Toolchains     []string        `json:"toolchains"`
	GPUs           []node.GPUInfo  `json:"gpus"`
	Labels         []string        `json:"labels,omitempty"`
	ReachableRepos []string        `json:"reachable_repos,omitempty"`
}

type nodeCLIInfoExt struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
	LoggedIn  *bool  `json:"logged_in,omitempty"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
}

func decodeNodeCapabilities(raw string) nodeCapabilitiesExt {
	var caps nodeCapabilitiesExt
	if strings.TrimSpace(raw) == "" {
		return caps
	}
	_ = json.Unmarshal([]byte(raw), &caps)
	return caps
}

// RepoRequirement describes one project repository the task needs on the node.
type RepoRequirement struct {
	RepositoryID int64
	Name         string
	RemoteURL    string
}

// NodeSelectionInput is the pure input for ResolveExecutionNode.
type NodeSelectionInput struct {
	Owner OwnerRef
	// BotNodeID is the Bot's configured run node (0 = local).
	BotNodeID int64
	// DependsOnNodeIDs are the execution nodes of upstream dependency tasks in
	// priority order (0 ignored except to know upstream is local).
	DependsOnNodeIDs []int64
	// Nodes are the owner-scoped nodes (including removed/offline; filtered
	// here).
	Nodes []store.Node
	// CliType is the task CLI ("claude", "codex", ...).
	CliType string
	// HasProviderEnv is true when the control plane resolved a Provider env for
	// the task (so node-local CLI login is not required).
	HasProviderEnv bool
	// RequiredToolchains are toolchains required by the selected scenes.
	RequiredToolchains []string
	// RequiredLabels must all be present in the node's capabilities.labels.
	RequiredLabels []string
	// RequireGPU requires the node to report at least one GPU.
	RequireGPU bool
	// Repos are the project repositories the task workspace needs.
	Repos []RepoRequirement
	// ActiveJobs maps node id -> currently running jobs on that node for
	// least-loaded parallel dispatch.
	ActiveJobs map[int64]int
}

// NodeSelectionResult is the chosen execution node + recorded reason.
type NodeSelectionResult struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
	Local    bool   `json:"local,omitempty"`
}

// ResolveExecutionNode implements the shared personal/team node selection:
//
//  1. same node as an upstream dependency task (if online + compatible);
//  2. the Bot's configured run node (online + compatible);
//  3. any other online compatible node owned by the same owner (personal user
//     nodes or the shared org worker pool), least active jobs first.
//
// When the Bot runs locally (BotNodeID == 0) the local machine is its run node
// and is chosen directly (existing local behavior). A Bot pinned to a remote
// node NEVER silently falls back to local: if no remote node is eligible a
// *NodeSelectionError is returned with per-candidate reasons.
func ResolveExecutionNode(in NodeSelectionInput) (NodeSelectionResult, error) {
	localFirst := in.BotNodeID <= 0
	if localFirst {
		// Bot's run node is the local machine. Local execution is assumed to
		// satisfy its own repository/toolchain requirements.
		return NodeSelectionResult{NodeID: 0, NodeName: "local", Reason: NodeSelectReasonBotLocal, Local: true}, nil
	}

	nodesByID := make(map[int64]store.Node, len(in.Nodes))
	for _, n := range in.Nodes {
		if n.OwnerType != in.Owner.Type || n.OwnerID != in.Owner.ID {
			continue
		}
		nodesByID[n.ID] = n
	}
	rejections := make([]NodeRejection, 0)
	eligible := make(map[int64]NodeSelectionResult)

	// Candidate evaluation cache so each candidate is checked once.
	eval := func(nodeID int64) (NodeSelectionResult, bool) {
		if res, ok := eligible[nodeID]; ok {
			return res, true
		}
		n, ok := nodesByID[nodeID]
		if !ok {
			rejections = append(rejections, NodeRejection{NodeID: nodeID, Reason: "not_found"})
			return NodeSelectionResult{}, false
		}
		if reason, detail := nodeRejectionReason(n, in); reason != "" {
			rejections = append(rejections, NodeRejection{NodeID: n.ID, NodeName: n.Name, Reason: reason, Detail: detail})
			return NodeSelectionResult{}, false
		}
		res := NodeSelectionResult{NodeID: n.ID, NodeName: n.Name}
		eligible[nodeID] = res
		return res, true
	}

	// 1. Upstream dependency node (same node as upstream task).
	for _, depNodeID := range in.DependsOnNodeIDs {
		if depNodeID <= 0 {
			continue
		}
		if res, ok := eval(depNodeID); ok {
			res.Reason = NodeSelectReasonUpstreamNode
			res.Detail = fmt.Sprintf("same node as upstream task (node %d)", depNodeID)
			return res, nil
		}
	}

	// 2. Bot's configured run node.
	if res, ok := eval(in.BotNodeID); ok {
		res.Reason = NodeSelectReasonBotNode
		return res, nil
	}

	// 3. Any other online compatible owner node — shared org worker pool / the
	// owner's other personal nodes — least active jobs wins.
	candidates := make([]store.Node, 0, len(nodesByID))
	for _, n := range nodesByID {
		if n.ID == in.BotNodeID {
			continue
		}
		candidates = append(candidates, n)
	}
	sort.Slice(candidates, func(i, j int) bool {
		ai, aj := in.ActiveJobs[candidates[i].ID], in.ActiveJobs[candidates[j].ID]
		if ai != aj {
			return ai < aj
		}
		return candidates[i].ID < candidates[j].ID
	})
	for _, n := range candidates {
		if res, ok := eval(n.ID); ok {
			res.Reason = NodeSelectReasonOwnerPool
			res.Detail = fmt.Sprintf("least loaded eligible owner node (active_jobs=%d)", in.ActiveJobs[res.NodeID])
			return res, nil
		}
	}

	return NodeSelectionResult{}, &NodeSelectionError{Owner: in.Owner, Detail: rejections}
}

// nodeRejectionReason returns a non-empty reason when node n cannot run the
// task described by in. Empty means eligible.
func nodeRejectionReason(n store.Node, in NodeSelectionInput) (reason, detail string) {
	if n.Status == "removed" || n.RevokedAt.Valid {
		return "node_removed", ""
	}
	if n.Status != "online" {
		return "node_offline", "status=" + n.Status
	}
	caps := decodeNodeCapabilities(n.Capabilities)

	// CLI installed + login status.
	if cli := requiredNodeCLI(in.CliType); cli != "" && len(caps.CLIs) > 0 {
		var found *nodeCLIInfoExt
		for i := range caps.CLIs {
			if strings.EqualFold(caps.CLIs[i].Name, cli) {
				found = &caps.CLIs[i]
				break
			}
		}
		if found == nil || !found.Available {
			return "cli_unavailable", cli
		}
		if !in.HasProviderEnv && found.LoggedIn != nil && !*found.LoggedIn {
			return "cli_not_logged_in", cli
		}
	}

	// Scene toolchains.
	if len(in.RequiredToolchains) > 0 {
		have := make(map[string]bool, len(caps.Toolchains))
		for _, t := range caps.Toolchains {
			have[strings.ToLower(strings.TrimSpace(t))] = true
		}
		for _, need := range in.RequiredToolchains {
			if !have[strings.ToLower(strings.TrimSpace(need))] {
				return "missing_toolchain", need
			}
		}
	}

	// Labels.
	if len(in.RequiredLabels) > 0 {
		have := make(map[string]bool, len(caps.Labels))
		for _, l := range caps.Labels {
			have[strings.ToLower(strings.TrimSpace(l))] = true
		}
		for _, need := range in.RequiredLabels {
			if !have[strings.ToLower(strings.TrimSpace(need))] {
				return "missing_label", need
			}
		}
	}

	// GPU.
	if in.RequireGPU && len(caps.GPUs) == 0 {
		return "missing_gpu", ""
	}

	// Repository reachability.
	if len(in.Repos) > 0 {
		if reason, detail := nodeReposReachable(n, caps, in.Repos); reason != "" {
			return reason, detail
		}
	}
	return "", ""
}

func nodeReposReachable(n store.Node, caps nodeCapabilitiesExt, repos []RepoRequirement) (string, string) {
	reachable := make(map[string]bool, len(caps.ReachableRepos))
	for _, r := range caps.ReachableRepos {
		key := strings.ToLower(strings.TrimSpace(r))
		if key != "" {
			reachable[key] = true
		}
	}
	hasGit := false
	for _, t := range caps.Toolchains {
		if strings.EqualFold(strings.TrimSpace(t), "git") {
			hasGit = true
			break
		}
	}
	for _, repo := range repos {
		remote := strings.TrimSpace(repo.RemoteURL)
		name := strings.TrimSpace(repo.Name)
		if len(reachable) > 0 {
			if (remote != "" && reachable[strings.ToLower(remote)]) ||
				(name != "" && reachable[strings.ToLower(name)]) ||
				reachable["*"] {
				continue
			}
			return "repo_unreachable", name
		}
		if remote == "" {
			// A local-only repository cannot be materialized on a remote node
			// unless the node explicitly advertises access to it.
			return "repo_unreachable", name
		}
		if len(caps.Toolchains) > 0 && !hasGit {
			return "missing_toolchain", "git"
		}
	}
	return "", ""
}

func requiredNodeCLI(cliType string) string {
	switch strings.ToLower(strings.TrimSpace(cliType)) {
	case "", "claude":
		return "claude"
	case "codex":
		return "codex"
	case "qwen":
		return "qwen"
	case "omp", "goose", "cursor", "niuniu", "dsh":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(cliType))
	}
}

// pendingNodeSelectionMetadata marks a task whose node selection is deferred
// until an eligible node comes online (recorded with the last rejection
// reasons so the UI can explain the wait).
const pendingNodeSelectionMetadata = "waiting_node"

// NodeSelectionMetadata is persisted in task/session metadata under
// metadata.execution_node.
type NodeSelectionMetadata struct {
	NodeID     int64  `json:"node_id"`
	NodeName   string `json:"node_name,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Local      bool   `json:"local,omitempty"`
	Pending    bool   `json:"pending,omitempty"`
	WaitReason string `json:"wait_reason,omitempty"`
	// State is "" (normal) or "waiting_reconnect" while a node is offline with
	// running jobs in flight.
	State string `json:"state,omitempty"`
}

func nodeSelectionMetadataJSON(res NodeSelectionResult) map[string]any {
	return map[string]any{
		"node_id":   res.NodeID,
		"node_name": res.NodeName,
		"reason":    res.Reason,
		"detail":    res.Detail,
		"local":     res.Local,
	}
}
