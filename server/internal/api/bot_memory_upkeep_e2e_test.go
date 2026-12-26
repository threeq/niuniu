package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotMemoryUpkeepE2E_VersionsDiffUndoAndDeleteProtection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv, db := testutil.SetupTestServer(t)
	q := store.New(db)
	ctx := context.Background()
	h := srv.Engine()

	p, err := q.CreateProject(ctx, store.CreateProjectParams{
		Name: "upkeep-project", OwnerType: "user", OwnerID: 0,
	})
	require.NoError(t, err)

	w := botReq(t, h, http.MethodPost, "/api/bots", `{"name":"整理助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var bot api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &bot))
	base := "/api/bots/" + itoa(bot.ID)

	// Core memory, user memory and a due memory.
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","kind":"core","content":"CORE-PROTECTED"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var coreResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &coreResp))

	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"user","content":"USER-PREFERENCE"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var userResp api.BotMemoryWriteResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &userResp))

	past := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	w = botReq(t, h, http.MethodPost, base+"/memories",
		`{"scope":"bot","content":"EXPIRED-FACT","expires_at":"`+past+`"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Duplicate project-scope memories (bypassing write-time dedup to simulate
	// legacy/concurrent duplicates).
	insertRaw := func(conf float64) store.BotMemory {
		m, ierr := q.CreateBotMemory(ctx, store.CreateBotMemoryParams{
			BotID: bot.ID, OwnerType: "user", OwnerID: 0,
			Scope: "project", ScopeID: p.ID, Kind: "note",
			Content: "DUP-PROJECT-FACT", Confidence: conf,
			SourceType: "manual", Version: 1, DedupKey: "dup-e2e",
		})
		require.NoError(t, ierr)
		return m
	}
	dupLow := insertRaw(0.4)
	dupHigh := insertRaw(0.9)

	// 1. Run tool-less upkeep: expires one memory and merges one duplicate pair.
	w = botReq(t, h, http.MethodPost, base+"/memory-upkeep/run", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var upkeep api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &upkeep))
	assert.True(t, upkeep.Changed)
	assert.Equal(t, 1, upkeep.Expired)
	assert.Equal(t, 1, upkeep.Merged)
	require.NotNil(t, upkeep.Version)
	// Three prior memory writes produced write versions v1..v3; upkeep is v4.
	assert.Equal(t, int64(4), upkeep.Version.Version)
	assert.Equal(t, service.BotMemoryVersionKindUpkeep, upkeep.Version.Kind)
	assert.Equal(t, service.BotAssetActorSystem, upkeep.Version.Author)
	assert.Equal(t, service.BotMemoryUpkeepSource, upkeep.Version.SourceType)
	assert.NotEmpty(t, upkeep.Version.Diff)
	require.NotNil(t, upkeep.AuditEvent)
	assert.Equal(t, service.BotAuditEventMemoryUpkeep, upkeep.AuditEvent.EventType)
	versionID := upkeep.Version.ID

	// 2. Version list, get and diff endpoints.
	w = botReq(t, h, http.MethodGet, base+"/memory-versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var versions []api.BotMemoryVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	require.Len(t, versions, 4)
	assert.Equal(t, versionID, versions[0].ID)

	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(versionID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var gotVersion api.BotMemoryVersionResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &gotVersion))
	assert.NotEmpty(t, gotVersion.BeforeSnapshot)
	assert.NotEmpty(t, gotVersion.AfterSnapshot)

	w = botReq(t, h, http.MethodGet, base+"/memory-versions/"+itoa(versionID)+"/diff", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var diffResp service.BotMemoryVersionDiff
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &diffResp))
	assert.Contains(t, diffResp.Diff, "status=expired")
	assert.Contains(t, diffResp.Diff, "status=superseded_by=")

	// Duplicate was retired; only the higher-confidence survivor remains active.
	w = botReq(t, h, http.MethodGet, base+"/memories?scope=project&scope_id="+itoa(p.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var active []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	require.Len(t, active, 1)
	assert.Equal(t, dupHigh.ID, active[0].ID)

	w = botReq(t, h, http.MethodGet, base+"/memories/"+itoa(dupLow.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var retired api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &retired))
	require.NotNil(t, retired.SupersededBy)
	assert.Equal(t, dupHigh.ID, *retired.SupersededBy)

	// 3. Undo creates a new version and restores the maintenance state.
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(versionID)+"/undo", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var undo api.BotMemoryUpkeepResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &undo))
	assert.True(t, undo.Changed)
	assert.Equal(t, 2, undo.Restored)
	require.NotNil(t, undo.Version)
	assert.Equal(t, int64(5), undo.Version.Version)
	assert.Equal(t, service.BotMemoryVersionKindUndo, undo.Version.Kind)
	assert.Equal(t, service.BotAssetActorOwner, undo.Version.Author)
	assert.Equal(t, service.BotMemoryUpkeepUndoSource, undo.Version.SourceType)
	require.NotNil(t, undo.AuditEvent)
	assert.Equal(t, service.BotAuditEventMemoryUpkeepUndo, undo.AuditEvent.EventType)

	w = botReq(t, h, http.MethodGet, base+"/memories?scope=project&scope_id="+itoa(p.ID), "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	active = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &active))
	assert.Len(t, active, 2, "undo restores the superseded duplicate")

	// History is append-only: write versions, upkeep and undo all remain.
	w = botReq(t, h, http.MethodGet, base+"/memory-versions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	versions = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &versions))
	assert.Len(t, versions, 5)

	// Undoing an older version while a newer one exists conflicts.
	w = botReq(t, h, http.MethodPost, base+"/memory-versions/"+itoa(versionID)+"/undo", "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_VERSION_CONFLICT", decodeErrorCode(t, w))

	// 4. Delete protection: core memory is forbidden, user memory requires
	// explicit Owner confirmation.
	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(coreResp.Memory.ID), "")
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_PROTECTED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(userResp.Memory.ID), "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "BOT_MEMORY_CONFIRM_REQUIRED", decodeErrorCode(t, w))

	w = botReq(t, h, http.MethodDelete, base+"/memories/"+itoa(userResp.Memory.ID)+"?confirm=1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Soft-deleted memories remain visible with include_deleted and search, and
	// can be restored by the owner.
	w = botReq(t, h, http.MethodGet, base+"/memories?include_deleted=1&q=preference", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listed []api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	require.Len(t, listed, 1)
	assert.Equal(t, userResp.Memory.ID, listed[0].ID)
	require.NotNil(t, listed[0].DeletedAt)

	w = botReq(t, h, http.MethodPost, base+"/memories/"+itoa(userResp.Memory.ID)+"/restore", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var restored api.BotMemoryResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &restored))
	assert.Nil(t, restored.DeletedAt)

	w = botReq(t, h, http.MethodGet, base+"/memories?scope=user", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	listed = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	require.Len(t, listed, 1)
	assert.Equal(t, userResp.Memory.ID, listed[0].ID)

	// 5. Audit trail records upkeep, undo, delete and restore attempts.
	w = botReq(t, h, http.MethodGet, base+"/audit-events?limit=100", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var events []api.BotAuditEventResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &events))
	types := map[string]int{}
	for _, ev := range events {
		types[ev.EventType]++
	}
	assert.GreaterOrEqual(t, types[service.BotAuditEventMemoryUpkeep], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventMemoryUpkeepUndo], 1)
	assert.GreaterOrEqual(t, types[service.BotAuditEventMemoryDelete], 3)
	assert.GreaterOrEqual(t, types[service.BotAuditEventMemoryRestore], 1)

	// 6. Versions are owner/bot isolated.
	w = botReq(t, h, http.MethodPost, "/api/bots", `{"name":"另一个助手"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var other api.BotResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &other))
	w = botReq(t, h, http.MethodGet, "/api/bots/"+itoa(other.ID)+"/memory-versions/"+itoa(versionID), "")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}
