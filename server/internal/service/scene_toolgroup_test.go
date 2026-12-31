package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestProjection_MergeEnableToolGroups covers the opt-in enable-group union
// across layers, deduped, with provenance — the symmetric counterpart of
// disable_tool_groups used to turn on privacy-sensitive tools (browser-history).
func TestProjection_MergeEnableToolGroups(t *testing.T) {
	p := NewProjection()
	p.MergeFrom(&SceneDefinition{EnableToolGroups: []string{"browser-history"}}, LayerOrigin(1))
	p.MergeFrom(&SceneDefinition{EnableToolGroups: []string{"browser-history", "future-group"}}, LayerOrigin(2))

	assert.Equal(t, []string{"browser-history", "future-group"}, p.EnableToolGroups)
	// browser-history was contributed by both layers; future-group only by layer 2.
	assert.Equal(t, []LayerOrigin{1}, p.Provenance["enable_tool_group:browser-history"])
	assert.Equal(t, []LayerOrigin{2}, p.Provenance["enable_tool_group:future-group"])
}
