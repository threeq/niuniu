package dsh

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/niuniu-dev/niuniu/internal/agentbackend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelectModelOption(t *testing.T) {
	opts := []ConfigOption{{ID: "model", Category: "model", Options: []ConfigValue{
		{Value: `["niuniu-p12","glm-5.1"]`, Name: "GLM-5.1"},
		{Value: `["niuniu-p13","glm-5.1"]`, Name: "GLM-5.1 (backup)"},
	}}}
	got, ok := SelectModelOption(opts, 13, "glm-5.1")
	if !ok || got != `["niuniu-p13","glm-5.1"]` {
		t.Fatalf("got %q ok=%v", got, ok)
	}
}

// TestSelectModelOptionExact pins the "never guess" rule: both halves must
// match, provider ids are not prefixes, and a model option is required.
func TestSelectModelOptionExact(t *testing.T) {
	opts := []ConfigOption{
		{ID: "reasoning_effort", Category: "model", Options: []ConfigValue{
			{Value: `["niuniu-p12","glm-5.1"]`}, // must be ignored: wrong option id
		}},
		{ID: "model", Category: "model", Options: []ConfigValue{
			{Value: `["niuniu-p12","glm-5.1"]`},
			{Value: `["niuniu-p120","glm-5.1"]`},
			{Value: `["niuniu-p13","glm-5.1"]`},
		}},
	}

	cases := []struct {
		name       string
		providerID int64
		modelID    string
		want       string
		wantOK     bool
	}{
		{"exact", 13, "glm-5.1", `["niuniu-p13","glm-5.1"]`, true},
		{"provider is not a prefix match", 12, "glm-5.1", `["niuniu-p12","glm-5.1"]`, true},
		{"unknown provider", 99, "glm-5.1", "", false},
		{"unknown model", 13, "glm-5.2", "", false},
		{"empty model", 13, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectModelOption(opts, tc.providerID, tc.modelID)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestSelectModelOptionModelIDEncoded verifies ids that need JSON escaping
// still match (and that the ORIGINAL DSH value is returned for the wire).
func TestSelectModelOptionModelIDEncoded(t *testing.T) {
	model := `deepseek-ai/DeepSeek-R1 "preview"`
	value := ModelOptionValue(7, model)
	opts := []ConfigOption{{ID: "model", Category: "model", Options: []ConfigValue{{Value: value}}}}

	got, ok := SelectModelOption(opts, 7, model)
	require.True(t, ok)
	assert.Equal(t, value, got)
}

// TestSelectModelOptionWhitespaceTolerated covers a DSH re-encoding of the
// opaque value with different whitespace: the provider/model pair still
// matches exactly, and the original string is echoed back.
func TestSelectModelOptionWhitespaceTolerated(t *testing.T) {
	const value = `[ "niuniu-p13" , "glm-5.1" ]`
	opts := []ConfigOption{{ID: "model", Category: "model", Options: []ConfigValue{{Value: value}}}}

	got, ok := SelectModelOption(opts, 13, "glm-5.1")
	require.True(t, ok)
	assert.Equal(t, value, got)
}

// TestParseConfigOptionsRealDSHShape pins DSH's real model option shape. The
// `model` option is GROUPED: options[].group carries a provider name and
// options[].options carries that provider's models. A previous flat parser
// mistook the group name "DeepSeek" for a model value.
func TestParseConfigOptionsRealDSHShape(t *testing.T) {
	raw := []byte(`[
		{"id":"model","name":"Model","category":"model","type":"select",
		 "currentValue":"[\"deepseek-official\",\"deepseek-flash\"]",
		 "options":[
			{"group":"deepseek-official","name":"DeepSeek","options":[
				{"value":"[\"deepseek-official\",\"deepseek-flash\"]","name":"deepseek-flash"}
			]},
			{"group":"niuniu-p13","name":"Zhipu","options":[
				{"value":"[\"niuniu-p13\",\"glm-5.1\"]","name":"GLM-5.1"}
			]}
		]},
		{"id":"reasoning_effort","name":"Reasoning effort","category":"thought_level","type":"select",
		 "currentValue":"high","options":[
			{"value":"off","name":"Off"},
			{"value":"high","name":"High"}
		]}
	]`)
	opts, err := parseConfigOptions(raw)
	require.NoError(t, err)
	require.Len(t, opts, 2)
	assert.Equal(t, "model", opts[0].ID)
	assert.Equal(t, "model", opts[0].Category)
	require.Len(t, opts[0].Options, 2)
	require.Len(t, opts[0].values(), 2)

	got, ok := SelectModelOption(opts, 13, "glm-5.1")
	require.True(t, ok)
	assert.Equal(t, `["niuniu-p13","glm-5.1"]`, got)

	got, ok = SelectModelOptionByRoute(opts, "deepseek-official", "deepseek-flash")
	require.True(t, ok)
	assert.Equal(t, `["deepseek-official","deepseek-flash"]`, got)

	effort, ok := SelectOptionValue(opts, ReasoningEffortConfigID, "high")
	require.True(t, ok)
	assert.Equal(t, "high", effort)
}

func processPID(b *Backend) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cmd == nil || b.cmd.Process == nil {
		return 0
	}
	return b.cmd.Process.Pid
}

// TestSetModelSwitchesOnExistingProcess is the end-to-end contract: the switch
// goes over `session/set_config_option`, the SAME process/session keeps
// serving turns afterwards, and no restart happens.
func TestSetModelSwitchesOnExistingProcess(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "config.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_CONFIG_MARKER="+marker)
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	pidBefore := processPID(be)
	require.NotZero(t, pidBefore)
	sessionBefore := be.SessionID()

	require.NoError(t, be.SetModel(ctx, 13, "glm-5.1"))

	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `model=["niuniu-p13","glm-5.1"]`)

	// Same process, same session: switching a model must not rebuild DSH.
	assert.Equal(t, pidBefore, processPID(be))
	assert.Equal(t, sessionBefore, be.SessionID())
	assert.False(t, be.Dead())

	// The backend still serves a turn after the switch.
	ch, err := be.Prompt(ctx, agentbackend.PromptRequest{Message: "after switch"})
	require.NoError(t, err)
	evs := drain(t, ch)
	require.NotEmpty(t, evs)
	assert.Equal(t, agentbackend.EventDone, evs[len(evs)-1].Type)
}

// TestSetReasoningEffort covers the per-session reasoning setting: a resumed
// session must receive an explicit set_config_option, and an unsupported level
// is a typed "not offered" error rather than a transport failure.
func TestSetReasoningEffort(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "config.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_CONFIG_MARKER="+marker)
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	require.NoError(t, be.SetReasoningEffort(ctx, "HIGH"))
	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "reasoning_effort=high")

	err = be.SetReasoningEffort(ctx, "ultra")
	require.ErrorIs(t, err, ErrModelOptionNotFound)
}

// TestSetModelUnknownPairFailsLoudly pins that a pairing the session did not
// offer produces an actionable error and sends NOTHING upstream.
func TestSetModelUnknownPairFailsLoudly(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	marker := filepath.Join(t.TempDir(), "config.txt")
	be := newBackend(t, "text-only", func(o *Options) {
		o.Env = append(o.Env, "FAKEDSH_CONFIG_MARKER="+marker)
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	err := be.SetModel(ctx, 99, "unknown-model")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "niuniu-p99")
	assert.Contains(t, err.Error(), "unknown-model")
	assert.Contains(t, err.Error(), "offered:")

	_, statErr := os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "no set_config_option should be sent on a mismatch")
	assert.False(t, be.Dead())
}

func TestSetModelRPCErrorPropagates(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "set-config-error", nil)
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	err := be.SetModel(ctx, 13, "glm-5.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model not available")
}

func TestSetModelTimeoutIsAnError(t *testing.T) {
	ctx, cancel := ctxT(t)
	defer cancel()

	be := newBackend(t, "set-config-silent", func(o *Options) {
		o.HandshakeTimeout = 2 * time.Second
	})
	require.NoError(t, be.Start(ctx))
	defer be.Close(ctx)

	err := be.SetModel(ctx, 13, "glm-5.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}

func TestParseConfigOptionsRejectsMalformed(t *testing.T) {
	_, err := parseConfigOptions([]byte(`{"id":"model"}`))
	require.Error(t, err)

	opts, err := parseConfigOptions(nil)
	require.NoError(t, err)
	assert.Empty(t, opts)
}
