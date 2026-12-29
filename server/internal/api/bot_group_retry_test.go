package api_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotGroupHandler_RetryDelivery(t *testing.T) {
	r, db, _, svc := setupBotGroupRouter(t)
	deliverer := &apiRecordingDeliverer{}
	svc.SetMessageDeliverer(deliverer)

	w := groupReq(t, r, http.MethodPost, "/api/bot-groups", "1",
		`{"name":"retry-api","settings":{"sender_target_cooldown_seconds":0}}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var group api.BotGroupResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &group))

	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":1}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodPost, "/api/bot-groups/"+itoa(group.ID)+"/members", "1", `{"bot_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	messagesPath := "/api/bot-groups/" + itoa(group.ID) + "/messages"

	// Initial send fails delivery but persists the message.
	deliverer.err = errors.New("deliver boom")
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"retry me","to_bot_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var failed api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &failed))
	require.Len(t, failed.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusFailed, failed.Deliveries[0].Status)
	retryPath := messagesPath + "/" + itoa(failed.ID) + "/retry"

	// Cross-owner retry concealed as 404; explicit foreign owner -> 403.
	w = groupReq(t, r, http.MethodPost, retryPath, "2", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = groupReq(t, r, http.MethodPost, retryPath+"?owner=user:1", "2", "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	// Invalid target / invalid body / missing message rejected.
	w = groupReq(t, r, http.MethodPost, retryPath, "1", `{"target_bot_id":0}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = groupReq(t, r, http.MethodPost, retryPath, "1", `{bad`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	w = groupReq(t, r, http.MethodPost, messagesPath+"/99999/retry", "1", "")
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Owner retries with empty body: all failed targets re-delivered.
	deliverer.err = nil
	w = groupReq(t, r, http.MethodPost, retryPath, "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var retried service.BotGroupRetryDeliveryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &retried))
	assert.Equal(t, failed.ID, retried.MessageID)
	require.Len(t, retried.Retried, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, retried.Retried[0].Status)
	assert.Equal(t, 1, retried.Retried[0].RetryCount)
	assert.Equal(t, int64(102), retried.Retried[0].WorkspaceID)
	calls := deliverer.snapshot()
	require.Len(t, calls, 1)
	assert.Contains(t, calls[0].content, "retry me")

	// Repeat retry is idempotent and does not re-deliver.
	w = groupReq(t, r, http.MethodPost, retryPath, "1", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var again service.BotGroupRetryDeliveryResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &again))
	assert.Empty(t, again.Retried)
	assert.Len(t, deliverer.snapshot(), 1)

	// Persisted message metadata shows the delivered result.
	w = groupReq(t, r, http.MethodGet, messagesPath, "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var history []api.BotGroupMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &history))
	require.NotEmpty(t, history)
	var meta struct {
		Deliveries []service.BotGroupMessageDelivery `json:"deliveries"`
	}
	require.NoError(t, json.Unmarshal(history[0].Metadata, &meta))
	require.Len(t, meta.Deliveries, 1)
	assert.Equal(t, service.BotGroupDeliveryStatusDelivered, meta.Deliveries[0].Status)
	assert.Equal(t, 1, meta.Deliveries[0].RetryCount)

	// Paused target: send is skipped, retry returns explicit 409 error.
	_, err := db.Exec(`UPDATE bots SET status = 'paused' WHERE id = 2`)
	require.NoError(t, err)
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"paused retry","to_bot_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var pausedMsg api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &pausedMsg))
	pausedRetryPath := messagesPath + "/" + itoa(pausedMsg.ID) + "/retry"
	w = groupReq(t, r, http.MethodPost, pausedRetryPath, "1", "")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_GROUP_BOT_PAUSED", decodeErrorCode(t, w))
	w = groupReq(t, r, http.MethodPost, pausedRetryPath, "1", `{"target_bot_id":2}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_GROUP_BOT_PAUSED", decodeErrorCode(t, w))

	// Resume then archive: retry returns explicit archived 400 error.
	_, err = db.Exec(`UPDATE bots SET status = 'archived' WHERE id = 2`)
	require.NoError(t, err)
	w = groupReq(t, r, http.MethodPost, pausedRetryPath, "1", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "BOT_GROUP_BOT_ARCHIVED", decodeErrorCode(t, w))
	_, err = db.Exec(`UPDATE bots SET status = 'active' WHERE id = 2`)
	require.NoError(t, err)
	w = groupReq(t, r, http.MethodPost, pausedRetryPath, "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Broadcast message has no failed delivery to retry.
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"broadcast"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var broadcast api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &broadcast))
	w = groupReq(t, r, http.MethodPost, messagesPath+"/"+itoa(broadcast.ID)+"/retry", "1", "")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "BOT_GROUP_NOTHING_TO_RETRY", decodeErrorCode(t, w))

	// Retry limit returns 429.
	_, err = db.Exec(`UPDATE bot_groups SET settings = '{"delivery_max_retries":1,"sender_target_cooldown_seconds":0}' WHERE id = ?`, group.ID)
	require.NoError(t, err)
	deliverer.err = errors.New("still failing")
	w = groupReq(t, r, http.MethodPost, messagesPath, "1", `{"content":"limit msg","to_bot_id":2}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var limitMsg api.BotGroupPostMessageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &limitMsg))
	limitRetryPath := messagesPath + "/" + itoa(limitMsg.ID) + "/retry"
	w = groupReq(t, r, http.MethodPost, limitRetryPath, "1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = groupReq(t, r, http.MethodPost, limitRetryPath, "1", "")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "BOT_GROUP_RETRY_LIMIT", decodeErrorCode(t, w))
}
