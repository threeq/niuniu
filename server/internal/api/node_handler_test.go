package api_test

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/niuniu-dev/niuniu/go-shared/pairingcrypto"
	"github.com/niuniu-dev/niuniu/internal/api"
	"github.com/niuniu-dev/niuniu/internal/node"
	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
)

type nodeTestIdentity struct {
	pub string
	fp  string
	id  *pairingcrypto.Identity
}

func newNodeTestIdentity(t *testing.T) nodeTestIdentity {
	t.Helper()
	id, err := pairingcrypto.GenerateIdentity()
	if err != nil {
		t.Fatalf("GenerateIdentity: %v", err)
	}
	return nodeTestIdentity{
		pub: base64.StdEncoding.EncodeToString(id.EdPub),
		fp:  node.ComputeFingerprint(id.EdPub),
		id:  id,
	}
}

type nodeTestEnv struct {
	router  *gin.Engine
	svc     *service.NodeService
	handler *api.NodeHandler
	q       *store.Queries
	db      *sql.DB
}

func setupNodeTestEnv(t *testing.T) *nodeTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, q := testutil.SetupDBRaw(t)
	db.SetMaxOpenConns(1)
	svc := service.NewNodeService(q, store.Wrap(db))
	svc.SetRateLimits(0, 0, 0)
	authz := service.NewAuthz(q, db)
	h := api.NewNodeHandler(svc, authz)
	h.DB = db

	r := gin.New()
	apiGroup := r.Group("/api")
	apiGroup.Use(func(c *gin.Context) {
		if v := c.GetHeader("X-Test-Uid"); v != "" {
			var uid int64
			for _, ch := range v {
				uid = uid*10 + int64(ch-'0')
			}
			c.Set("auth_user_id", uid)
		}
		c.Next()
	})
	apiGroup.GET("/nodes", h.List)
	apiGroup.POST("/nodes/pairing/start", h.StartPairing)
	apiGroup.POST("/nodes/pairing/claim", h.ClaimPairing)
	apiGroup.POST("/nodes/pairing/confirm", h.ConfirmPairing)
	apiGroup.GET("/nodes/:id", h.Get)
	apiGroup.DELETE("/nodes/:id", h.Remove)
	r.POST("/api/node-pairing/sessions", h.StartPairing)
	r.GET("/api/node-pairing/sessions/:id", h.PollPairing)
	r.GET("/ws/nodes/:id", h.NodeChannel)

	return &nodeTestEnv{router: r, svc: svc, handler: h, q: q, db: db}
}

func nodeReq(t *testing.T, r *gin.Engine, method, path, uid, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if uid != "" {
		req.Header.Set("X-Test-Uid", uid)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type pairingCreateAPIResp struct {
	PairingID  string    `json:"pairing_id"`
	Code       string    `json:"code"`
	ExpiresAt  time.Time `json:"expires_at"`
	TTLSeconds int       `json:"ttl_seconds"`
	PairSecret string    `json:"pair_secret"`
	PairingURL string    `json:"pairing_url"`
	NodeID     int64     `json:"node_id"`
}

type pairingActionAPIResp struct {
	Node      api.NodeResponse `json:"node"`
	PairingID string           `json:"pairing_id"`
	Status    string           `json:"status"`
}

func startPairingAPI(t *testing.T, env *nodeTestEnv, ident nodeTestIdentity) pairingCreateAPIResp {
	t.Helper()
	body := map[string]any{
		"public_key":   ident.pub,
		"fingerprint":  ident.fp,
		"name":         "node-a",
		"os":           "linux",
		"arch":         "arm64",
		"version":      "1.0.0",
		"capabilities": map[string]any{"os": "linux", "arch": "arm64"},
	}
	raw, _ := json.Marshal(body)
	w := nodeReq(t, env.router, http.MethodPost, "/api/node-pairing/sessions", "", string(raw), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("start pairing status=%d body=%s", w.Code, w.Body.String())
	}
	var resp pairingCreateAPIResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	return resp
}

func TestNodeHandler_PairingFlowAndOwnerIsolation(t *testing.T) {
	env := setupNodeTestEnv(t)
	ident := newNodeTestIdentity(t)

	created := startPairingAPI(t, env, ident)
	if len(created.Code) != 6 || created.PairSecret == "" || created.PairingID == "" || created.NodeID <= 0 {
		t.Fatalf("unexpected create response: %+v", created)
	}
	if created.TTLSeconds != 600 || !strings.Contains(created.PairingURL, created.Code) {
		t.Fatalf("unexpected ttl/link: %+v", created)
	}

	// Node polls pending with pair secret.
	w := nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/"+created.PairingID, "", "", map[string]string{"X-Pair-Secret": created.PairSecret})
	if w.Code != http.StatusOK {
		t.Fatalf("poll status=%d body=%s", w.Code, w.Body.String())
	}
	var poll node.PairingPollResponse
	if err := json.Unmarshal(w.Body.Bytes(), &poll); err != nil {
		t.Fatal(err)
	}
	if poll.Status != "pending" || poll.NodeID != created.NodeID || poll.NodeToken != "" {
		t.Fatalf("unexpected poll: %+v", poll)
	}
	// Wrong secret rejected.
	w = nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/"+created.PairingID, "", "", map[string]string{"X-Pair-Secret": "bad"})
	if w.Code != http.StatusForbidden || decodeErrorCode(t, w) != "PAIRING_SECRET_INVALID" {
		t.Fatalf("wrong secret status=%d body=%s", w.Code, w.Body.String())
	}

	// Claim by user 1.
	claimBody := `{"code":"` + created.Code + `"}`
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", claimBody, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", w.Code, w.Body.String())
	}
	var claimResp pairingActionAPIResp
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil {
		t.Fatal(err)
	}
	if claimResp.Status != "claimed" || claimResp.Node.ID != created.NodeID || claimResp.Node.OwnerID != 1 || claimResp.Node.OwnerType != "user" {
		t.Fatalf("unexpected claim response: %+v", claimResp)
	}

	// Cross-owner claim/confirm rejected.
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "2", claimBody, nil)
	if w.Code != http.StatusForbidden || decodeErrorCode(t, w) != "PAIRING_FORBIDDEN" {
		t.Fatalf("cross-owner claim status=%d body=%s", w.Code, w.Body.String())
	}
	confirmByID := `{"pairing_id":"` + created.PairingID + `","code":"` + created.Code + `"}`
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/confirm", "2", confirmByID, nil)
	if w.Code != http.StatusForbidden || decodeErrorCode(t, w) != "PAIRING_FORBIDDEN" {
		t.Fatalf("cross-owner confirm status=%d body=%s", w.Code, w.Body.String())
	}

	// Confirm by user 1.
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/confirm", "1", confirmByID, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "token_hash") {
		t.Fatal("confirm response leaked token_hash")
	}
	var confirmResp pairingActionAPIResp
	if err := json.Unmarshal(w.Body.Bytes(), &confirmResp); err != nil {
		t.Fatal(err)
	}
	if confirmResp.Status != "confirmed" || confirmResp.Node.Status != "offline" || confirmResp.Node.PairedAt == nil {
		t.Fatalf("unexpected confirm response: %+v", confirmResp)
	}

	// Node polls and gets the token once.
	w = nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/"+created.PairingID, "", "", map[string]string{"X-Pair-Secret": created.PairSecret})
	if w.Code != http.StatusOK {
		t.Fatalf("poll confirmed status=%d body=%s", w.Code, w.Body.String())
	}
	var polled node.PairingPollResponse
	if err := json.Unmarshal(w.Body.Bytes(), &polled); err != nil {
		t.Fatal(err)
	}
	if polled.Status != "confirmed" || !strings.HasPrefix(polled.NodeToken, "nnt_") {
		t.Fatalf("unexpected confirmed poll: %+v", polled)
	}
	token := polled.NodeToken
	w = nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/"+created.PairingID, "", "", map[string]string{"X-Pair-Secret": created.PairSecret})
	if w.Code != http.StatusOK {
		t.Fatalf("second poll status=%d", w.Code)
	}
	if strings.Contains(w.Body.String(), token) {
		t.Fatal("node token delivered more than once")
	}

	// Re-use rejected.
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", claimBody, nil)
	if w.Code != http.StatusConflict || decodeErrorCode(t, w) != "PAIRING_ALREADY_USED" {
		t.Fatalf("re-claim status=%d body=%s", w.Code, w.Body.String())
	}

	// List/detail owner isolation + DTO hygiene.
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes", "1", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "token_hash") || strings.Contains(w.Body.String(), token) {
		t.Fatal("node list leaked token material")
	}
	var list []api.NodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != created.NodeID || list[0].Online || list[0].Fingerprint != ident.fp {
		t.Fatalf("unexpected list: %+v", list)
	}
	if string(list[0].Capabilities) == "" || string(list[0].Inventory) == "" {
		t.Fatalf("expected capabilities/inventory JSON objects: %+v", list[0])
	}
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes", "2", "", nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("owner2 list status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes/"+strconv.FormatInt(created.NodeID, 10), "2", "", nil)
	if w.Code != http.StatusForbidden || decodeErrorCode(t, w) != "NODE_FORBIDDEN" {
		t.Fatalf("cross-owner get status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(created.NodeID, 10), "2", "", nil)
	if w.Code != http.StatusForbidden || decodeErrorCode(t, w) != "NODE_FORBIDDEN" {
		t.Fatalf("cross-owner delete status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes/"+strconv.FormatInt(created.NodeID, 10), "1", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("owner get status=%d body=%s", w.Code, w.Body.String())
	}

	// Remove -> removed, token revoked, hidden from default list.
	w = nodeReq(t, env.router, http.MethodDelete, "/api/nodes/"+strconv.FormatInt(created.NodeID, 10), "1", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", w.Code, w.Body.String())
	}
	var removed api.NodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &removed); err != nil {
		t.Fatal(err)
	}
	if removed.Status != "removed" || removed.RevokedAt == nil || removed.Online {
		t.Fatalf("unexpected removed node: %+v", removed)
	}
	if _, err := env.svc.AuthenticateNodeToken(t.Context(), created.NodeID, token); err == nil {
		t.Fatal("revoked token still accepted")
	}
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes", "1", "", nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("default list after remove status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodGet, "/api/nodes?include_removed=1", "1", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"removed"`) {
		t.Fatalf("include_removed list status=%d body=%s", w.Code, w.Body.String())
	}

	// Duplicate identity conflict while active: pair again first.
	ident2 := newNodeTestIdentity(t)
	created2 := startPairingAPI(t, env, ident2)
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"code":"`+created2.Code+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("claim2 status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/confirm", "1", `{"pairing_id":"`+created2.PairingID+`","code":"`+created2.Code+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm2 status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/node-pairing/sessions", "", mustJSON(map[string]any{
		"public_key": ident2.pub, "fingerprint": ident2.fp, "name": "dup",
	}), nil)
	if w.Code != http.StatusConflict || decodeErrorCode(t, w) != "NODE_FINGERPRINT_CONFLICT" {
		t.Fatalf("duplicate fingerprint status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestNodeHandler_PairingErrors(t *testing.T) {
	env := setupNodeTestEnv(t)
	env.svc.SetMaxPairingAttempts(2)
	ident := newNodeTestIdentity(t)
	created := startPairingAPI(t, env, ident)

	// Malformed code.
	w := nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"code":"abc"}`, nil)
	if w.Code != http.StatusBadRequest || decodeErrorCode(t, w) != "PAIRING_INVALID_CODE" {
		t.Fatalf("malformed code status=%d body=%s", w.Code, w.Body.String())
	}
	// Unknown valid-looking code.
	unknownCode := "999999"
	if created.Code == unknownCode {
		unknownCode = "999998"
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"code":"`+unknownCode+`"}`, nil)
	if w.Code != http.StatusNotFound || decodeErrorCode(t, w) != "PAIRING_NOT_FOUND" {
		t.Fatalf("unknown code status=%d body=%s", w.Code, w.Body.String())
	}

	// Wrong code with pairing id consumes attempts and then rate limits attempts.
	wrong := "000000"
	if wrong == created.Code {
		wrong = "000001"
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"pairing_id":"`+created.PairingID+`","code":"`+wrong+`"}`, nil)
	if w.Code != http.StatusBadRequest || decodeErrorCode(t, w) != "PAIRING_INVALID_CODE" {
		t.Fatalf("wrong code #1 status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"pairing_id":"`+created.PairingID+`","code":"`+wrong+`"}`, nil)
	if w.Code != http.StatusTooManyRequests || decodeErrorCode(t, w) != "PAIRING_TOO_MANY_ATTEMPTS" {
		t.Fatalf("wrong code #2 status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"pairing_id":"`+created.PairingID+`","code":"`+created.Code+`"}`, nil)
	if w.Code != http.StatusTooManyRequests || decodeErrorCode(t, w) != "PAIRING_TOO_MANY_ATTEMPTS" {
		t.Fatalf("correct code after limit status=%d body=%s", w.Code, w.Body.String())
	}

	// Confirm before claim.
	ident2 := newNodeTestIdentity(t)
	created2 := startPairingAPI(t, env, ident2)
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/confirm", "1", `{"pairing_id":"`+created2.PairingID+`","code":"`+created2.Code+`"}`, nil)
	if w.Code != http.StatusConflict || decodeErrorCode(t, w) != "PAIRING_NOT_CLAIMED" {
		t.Fatalf("confirm before claim status=%d body=%s", w.Code, w.Body.String())
	}

	// Expired session.
	now := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	env.svc.SetPairingTTL(time.Minute)
	ident3 := newNodeTestIdentity(t)
	created3 := startPairingAPI(t, env, ident3)
	now = now.Add(2 * time.Minute)
	w = nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/"+created3.PairingID, "", "", map[string]string{"X-Pair-Secret": created3.PairSecret})
	if w.Code != http.StatusGone || decodeErrorCode(t, w) != "PAIRING_EXPIRED" {
		t.Fatalf("poll expired status=%d body=%s", w.Code, w.Body.String())
	}
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/claim", "1", `{"code":"`+created3.Code+`"}`, nil)
	if w.Code != http.StatusGone || decodeErrorCode(t, w) != "PAIRING_EXPIRED" {
		t.Fatalf("claim expired status=%d body=%s", w.Code, w.Body.String())
	}

	// Invalid identity.
	w = nodeReq(t, env.router, http.MethodPost, "/api/node-pairing/sessions", "", `{"public_key":"bad","name":"x"}`, nil)
	if w.Code != http.StatusBadRequest || decodeErrorCode(t, w) != "INVALID_NODE_IDENTITY" {
		t.Fatalf("bad identity status=%d body=%s", w.Code, w.Body.String())
	}

	// Unknown pairing id poll.
	w = nodeReq(t, env.router, http.MethodGet, "/api/node-pairing/sessions/nope", "", "", map[string]string{"X-Pair-Secret": "x"})
	if w.Code != http.StatusNotFound || decodeErrorCode(t, w) != "PAIRING_NOT_FOUND" {
		t.Fatalf("unknown pairing poll status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestNodeHandler_PairingStartAliasAndRateLimit(t *testing.T) {
	env := setupNodeTestEnv(t)
	env.svc.SetRateLimits(1, 0, time.Minute)
	ident := newNodeTestIdentity(t)
	w := nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/start", "", mustJSON(map[string]any{
		"public_key": ident.pub, "fingerprint": ident.fp, "name": "alias",
	}), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("start alias status=%d body=%s", w.Code, w.Body.String())
	}
	ident2 := newNodeTestIdentity(t)
	w = nodeReq(t, env.router, http.MethodPost, "/api/nodes/pairing/start", "", mustJSON(map[string]any{
		"public_key": ident2.pub, "fingerprint": ident2.fp, "name": "alias2",
	}), nil)
	if w.Code != http.StatusTooManyRequests || decodeErrorCode(t, w) != "RATE_LIMITED" {
		t.Fatalf("rate limited start status=%d body=%s", w.Code, w.Body.String())
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
