package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotGroupMCP_RetryDelivery(t *testing.T) {
	e := newBotGroupMCPEnv(t)
	wsA := itoa(e.botA.MainWorkspaceID.Int64)
	wsOut := itoa(e.outsider.MainWorkspaceID.Int64)
	base := "/mcp/workspaces/" + wsA + "/bot/groups/" + itoa(e.group.ID) + "/messages"

	// Initial send fails delivery but message is persisted.
	e.deliverer.err = errors.New("deliver boom")
	w := groupMCPReq(t, e.engine, http.MethodPost, base, e.tokenA,
		`{"text":"retry mcp msg","to_bot_id":`+itoa(e.botB.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var sent service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &sent))
	require.Len(t, sent.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, sent.Deliveries[0].Status)

	retryPath := base + "/" + itoa(sent.MessageID) + "/retry"

	// Token workspace mismatch rejected.
	w = groupMCPReq(t, e.engine, http.MethodPost, retryPath, e.tokenB, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	// Cross-owner group concealed as 404.
	foreignPath := "/mcp/workspaces/" + wsA + "/bot/groups/" + itoa(e.foreignGroup.ID) + "/messages/" + itoa(sent.MessageID) + "/retry"
	w = groupMCPReq(t, e.engine, http.MethodPost, foreignPath, e.tokenA, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	// Non-member bot workspace rejected.
	outsiderPath := "/mcp/workspaces/" + wsOut + "/bot/groups/" + itoa(e.group.ID) + "/messages/" + itoa(sent.MessageID) + "/retry"
	w = groupMCPReq(t, e.engine, http.MethodPost, outsiderPath, e.tokenOut, "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Equal(t, "BOT_GROUP_MEMBER_REQUIRED", decodeErrorCode(t, w))
	// Invalid message id / missing message.
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/abc/retry", e.tokenA, "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = groupMCPReq(t, e.engine, http.MethodPost, base+"/99999/retry", e.tokenA, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	// Target not addressed by the message.
	w = groupMCPReq(t, e.engine, http.MethodPost, retryPath, e.tokenA, `{"target_bot_id":`+itoa(e.botC.ID)+`}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Retry by a group member succeeds and re-delivers once.
	e.deliverer.err = nil
	w = groupMCPReq(t, e.engine, http.MethodPost, retryPath, e.tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var res service.BotGroupRetryDeliveryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, sent.MessageID, res.MessageID)
	require.Len(t, res.Retried, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, res.Retried[0].Status)
	assert.Equal(t, 1, res.Retried[0].RetryCount)
	assert.Equal(t, e.botB.MainWorkspaceID.Int64, res.Retried[0].WorkspaceID)
	calls := e.deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Contains(t, calls[0].Content, "retry mcp msg")

	// Repeated retry is a no-op.
	w = groupMCPReq(t, e.engine, http.MethodPost, retryPath, e.tokenA, "{}")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var noop service.BotGroupRetryDeliveryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &noop))
	assert.Empty(t, noop.Retried)
	assert.Len(t, e.deliverer.snapshot(), 1)

	// Paused target returns a clear conflict error and audit records the bot actor.
	paused := service.BotStatusPaused
	_, err := e.botSvc.UpdateBot(context.Background(), e.owner, e.botC.ID, service.UpdateBotInput{Status: &paused})
	require.NoError(t, err)
	w = groupMCPReq(t, e.engine, http.MethodPost, base, e.tokenA,
		`{"text":"paused mcp","to_bot_id":`+itoa(e.botC.ID)+`}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var pausedSent service.BotGroupSendResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pausedSent))
	require.Len(t, pausedSent.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusSkipped, pausedSent.Deliveries[0].Status)
	pausedRetryPath := base + "/" + itoa(pausedSent.MessageID) + "/retry"
	w = groupMCPReq(t, e.engine, http.MethodPost, pausedRetryPath, e.tokenA, "")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_GROUP_BOT_PAUSED", decodeErrorCode(t, w))

	events, err := e.groupSvc.ListBotGroupAuditEvents(context.Background(), e.owner, e.group.ID, 200)
	require.NoError(t, err)
	foundBotRetry := false
	for _, ev := range events {
		assert.NotContains(t, ev.Details, "retry mcp msg")
		if ev.EventType == service.BotGroupAuditMessageDeliveryRetried &&
			ev.ActorBotID.Valid && ev.ActorBotID.Int64 == e.botA.ID {
			foundBotRetry = true
		}
	}
	assert.True(t, foundBotRetry)
}
