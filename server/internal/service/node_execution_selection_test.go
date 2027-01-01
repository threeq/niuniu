package service

import (
	"errors"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/require"
)

func testNode(id int64, ownerType string, ownerID int64, status, caps string) store.Node {
	return store.Node{
		ID:           id,
		OwnerType:    ownerType,
		OwnerID:      ownerID,
		Name:         "node-" + string(rune('0'+id%10)),
		Status:       status,
		Capabilities: caps,
	}
}

func TestResolveExecutionNode_LocalBotReturnsLocal(t *testing.T) {
	owner := OwnerRef{Type: "user", ID: 1}
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     owner,
		BotNodeID: 0,
		Nodes:     []store.Node{testNode(5, "user", 1, "online", `{}`)},
		CliType:   "claude",
	})
	require.NoError(t, err)
	require.True(t, res.Local)
	require.Equal(t, int64(0), res.NodeID)
	require.Equal(t, NodeSelectReasonBotLocal, res.Reason)
}

func TestResolveExecutionNode_PrefersBotNode(t *testing.T) {
	owner := OwnerRef{Type: "user", ID: 1}
	caps := `{"clis":[{"name":"claude","available":true}]}`
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     owner,
		BotNodeID: 2,
		Nodes: []store.Node{
			testNode(2, "user", 1, "online", caps),
			testNode(3, "user", 1, "online", caps),
		},
		CliType:   "claude",
		ActiveJobs: map[int64]int{2: 5, 3: 0},
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), res.NodeID)
	require.Equal(t, NodeSelectReasonBotNode, res.Reason)
}

func TestResolveExecutionNode_BotNodeOfflineFallsToOwnerPoolNotLocal(t *testing.T) {
	owner := OwnerRef{Type: "user", ID: 1}
	caps := `{"clis":[{"name":"claude","available":true}]}`
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     owner,
		BotNodeID: 2,
		Nodes: []store.Node{
			testNode(2, "user", 1, "offline", caps),
			testNode(3, "user", 1, "online", caps),
		},
		CliType: "claude",
	})
	require.NoError(t, err)
	require.Equal(t, int64(3), res.NodeID)
	require.Equal(t, NodeSelectReasonOwnerPool, res.Reason)
	require.False(t, res.Local)
}

func TestResolveExecutionNode_NoEligibleNodeFailsExplicitly(t *testing.T) {
	owner := OwnerRef{Type: "user", ID: 1}
	caps := `{"clis":[{"name":"claude","available":true}]}`
	_, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     owner,
		BotNodeID: 2,
		Nodes: []store.Node{
			testNode(2, "user", 1, "offline", caps),
			testNode(3, "user", 99, "online", caps), // other owner
		},
		CliType: "claude",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNoEligibleExecutionNode))
	var selErr *NodeSelectionError
	require.True(t, errors.As(err, &selErr))
	require.NotEmpty(t, selErr.Detail)
	require.Equal(t, "node_offline", selErr.Detail[0].Reason)
}

func TestResolveExecutionNode_DependsOnUpstreamNode(t *testing.T) {
	owner := OwnerRef{Type: "org", ID: 7}
	caps := `{"clis":[{"name":"claude","available":true}]}`
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:            owner,
		BotNodeID:        10,
		DependsOnNodeIDs: []int64{11},
		Nodes: []store.Node{
			testNode(10, "org", 7, "online", caps),
			testNode(11, "org", 7, "online", caps),
		},
		CliType:    "claude",
		ActiveJobs: map[int64]int{10: 0, 11: 4},
	})
	require.NoError(t, err)
	require.Equal(t, int64(11), res.NodeID)
	require.Equal(t, NodeSelectReasonUpstreamNode, res.Reason)
}

func TestResolveExecutionNode_OwnerPoolLeastLoaded(t *testing.T) {
	owner := OwnerRef{Type: "org", ID: 7}
	caps := `{"clis":[{"name":"claude","available":true}]}`
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     owner,
		BotNodeID: 10,
		Nodes: []store.Node{
			testNode(10, "org", 7, "offline", caps),
			testNode(11, "org", 7, "online", caps),
			testNode(12, "org", 7, "online", caps),
		},
		CliType:    "claude",
		ActiveJobs: map[int64]int{10: 3, 11: 2, 12: 1},
	})
	require.NoError(t, err)
	require.Equal(t, int64(12), res.NodeID)
	require.Equal(t, NodeSelectReasonOwnerPool, res.Reason)
}

func TestResolveExecutionNode_CapabilityFilters(t *testing.T) {
	owner := OwnerRef{Type: "org", ID: 7}
	capsNoCLI := `{"clis":[{"name":"claude","available":false}]}`
	capsLoggedOut := `{"clis":[{"name":"claude","available":true,"logged_in":false}]}`
	capsFull := `{"clis":[{"name":"claude","available":true,"logged_in":true}],"toolchains":["git","node","go"],"labels":["gpu-a100"],"gpus":[{"vendor":"nvidia","name":"A100"}],"reachable_repos":["git@example.com:team/app.git"]}`
	nodes := []store.Node{
		testNode(20, "org", 7, "online", capsNoCLI),
		testNode(21, "org", 7, "online", capsLoggedOut),
		testNode(22, "org", 7, "online", capsFull),
	}

	// Missing CLI -> node 20 rejected, node 22 chosen.
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 20, Nodes: nodes, CliType: "claude",
	})
	require.NoError(t, err)
	require.Equal(t, int64(22), res.NodeID)

	// Logged-out CLI rejected when no provider env; allowed when provider env
	// resolves on the control plane.
	_, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 21,
		Nodes: []store.Node{testNode(21, "org", 7, "online", capsLoggedOut)},
		CliType: "claude",
	})
	require.Error(t, err)
	var selErr *NodeSelectionError
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "cli_not_logged_in", selErr.Detail[0].Reason)

	res, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 21,
		Nodes: []store.Node{testNode(21, "org", 7, "online", capsLoggedOut)},
		CliType: "claude", HasProviderEnv: true,
	})
	require.NoError(t, err)
	require.Equal(t, int64(21), res.NodeID)

	// Toolchain, labels, GPU and repo reachability checks on node 22.
	res, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 22,
		Nodes:              []store.Node{testNode(22, "org", 7, "online", capsFull)},
		CliType:            "claude",
		RequiredToolchains: []string{"go", "node"},
		RequiredLabels:     []string{"gpu-a100"},
		RequireGPU:         true,
		Repos:              []RepoRequirement{{RepositoryID: 1, Name: "app", RemoteURL: "git@example.com:team/app.git"}},
	})
	require.NoError(t, err)
	require.Equal(t, int64(22), res.NodeID)

	_, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 22,
		Nodes:              []store.Node{testNode(22, "org", 7, "online", capsFull)},
		CliType:            "claude",
		RequiredToolchains: []string{"docker"},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "missing_toolchain", selErr.Detail[0].Reason)

	_, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 22,
		Nodes:          []store.Node{testNode(22, "org", 7, "online", capsFull)},
		CliType:        "claude",
		RequiredLabels: []string{"arm64"},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "missing_label", selErr.Detail[0].Reason)

	_, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 22,
		Nodes:       []store.Node{testNode(22, "org", 7, "online", `{"clis":[{"name":"claude","available":true}],"toolchains":["git"]}`)},
		CliType:     "claude",
		RequireGPU:  true,
		Repos:       []RepoRequirement{{RepositoryID: 1, Name: "local", RemoteURL: ""}},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "missing_gpu", selErr.Detail[0].Reason)

	_, err = ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 22,
		Nodes:   []store.Node{testNode(22, "org", 7, "online", `{"clis":[{"name":"claude","available":true}],"toolchains":["git"]}`)},
		CliType: "claude",
		Repos:   []RepoRequirement{{RepositoryID: 1, Name: "local", RemoteURL: ""}},
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "repo_unreachable", selErr.Detail[0].Reason)
}

func TestResolveExecutionNode_PersonalIsolationAndTeamPool(t *testing.T) {
	caps := `{"clis":[{"name":"claude","available":true}],"toolchains":["git"]}`
	// Org pool: multiple org nodes are shared across bots/tasks in that org.
	orgOwner := OwnerRef{Type: "org", ID: 7}
	res, err := ResolveExecutionNode(NodeSelectionInput{
		Owner:     orgOwner,
		BotNodeID: 30,
		Nodes: []store.Node{
			testNode(30, "org", 7, "online", caps),
			testNode(31, "org", 7, "online", caps),
			testNode(32, "user", 7, "online", caps), // personal node must not leak into org pool
		},
		CliType: "claude",
	})
	require.NoError(t, err)
	require.Equal(t, int64(30), res.NodeID)

	// Personal owner only sees own user-scoped nodes.
	userOwner := OwnerRef{Type: "user", ID: 1}
	res, err = ResolveExecutionNode(NodeSelectionInput{
		Owner:     userOwner,
		BotNodeID: 40,
		Nodes: []store.Node{
			testNode(40, "user", 1, "online", caps),
			testNode(41, "user", 2, "online", caps), // other user
			testNode(42, "org", 1, "online", caps),  // org node not in user scope
		},
		CliType: "claude",
	})
	require.NoError(t, err)
	require.Equal(t, int64(40), res.NodeID)
}

func TestResolveExecutionNode_RemovedNodeRejected(t *testing.T) {
	owner := OwnerRef{Type: "user", ID: 1}
	removed := testNode(50, "user", 1, "removed", `{}`)
	_, err := ResolveExecutionNode(NodeSelectionInput{
		Owner: owner, BotNodeID: 50, Nodes: []store.Node{removed}, CliType: "claude",
	})
	require.Error(t, err)
	var selErr *NodeSelectionError
	require.ErrorAs(t, err, &selErr)
	require.Equal(t, "node_removed", selErr.Detail[0].Reason)
}
