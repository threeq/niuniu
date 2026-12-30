package completion_test

import (
	"context"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/completion"
	"github.com/niuniu-dev/niuniu/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolver_DefaultPolicyWithoutMetadata(t *testing.T) {
	ctx := context.Background()
	r := completion.NewResolver(nil)

	got, err := r.Resolve(ctx, store.Session{})
	require.NoError(t, err)
	assert.Equal(t, completion.DefaultPolicy(), got.Policy)
	assert.Equal(t, completion.SourceDefault, got.Source)
}

func TestResolver_SessionMetadataAutohost(t *testing.T) {
	ctx := context.Background()
	r := completion.NewResolver(nil)

	// Partial override merges over defaults.
	sess := store.Session{Metadata: `{"autohost":{"max_rounds":7,"token_budget":12000,"require_review":true}}`}
	got, err := r.Resolve(ctx, sess)
	require.NoError(t, err)
	assert.Equal(t, completion.SourceSessionMetadata, got.Source)
	assert.True(t, got.AutohostEnabled)
	assert.Equal(t, int64(7), got.MaxRounds)
	assert.Equal(t, int64(12000), got.TokenBudget)
	assert.True(t, got.StopOnDecision)
	assert.True(t, got.RequireReview)

	// Invalid JSON falls back to defaults.
	got, err = r.Resolve(ctx, store.Session{Metadata: `{not-json`})
	require.NoError(t, err)
	assert.Equal(t, completion.DefaultPolicy(), got.Policy)
	assert.Equal(t, completion.SourceDefault, got.Source)

	// ResolveSessionID with nil queries also degrades to defaults.
	got, err = r.ResolveSessionID(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, completion.DefaultPolicy(), got.Policy)
}

func TestEnsureProjectDefaults_Noop(t *testing.T) {
	require.NoError(t, completion.EnsureProjectDefaults(context.Background(), nil, 1))
	require.NoError(t, completion.BackfillProjectDefaults(context.Background(), nil))
}
