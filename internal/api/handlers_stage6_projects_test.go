package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
)

func TestStage6ProjectsLexiconCartridgesNodesVisibilityAPI(t *testing.T) {
	f := newStage6APIFixture(t, true)
	const base = "/api/v2/projects/proj-alpha"

	// Invalid/empty segments -> 404 after auth
	if r := f.h.doJSON(t, http.MethodGet, base+"/unknown", nil, f.adminCookie, nil); r.Code != http.StatusNotFound {
		t.Fatalf("unknown project subpath = %d, want 404", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, base+"//lexicon", nil, f.adminCookie, nil); r.Code != http.StatusNotFound {
		t.Fatalf("empty segment = %d, want 404", r.Code)
	}

	// Visibility GET default private + non-nil active_cartridges + mode=stage6
	if r := f.h.doJSON(t, http.MethodGet, base+"/visibility", nil, f.opCookie, nil); r.Code != http.StatusOK ||
		!strings.Contains(r.Body.String(), `"mode":"stage6"`) ||
		!strings.Contains(r.Body.String(), `"visibility":"private"`) || !strings.Contains(r.Body.String(), `"active_cartridges":[]`) {
		t.Fatalf("GET visibility = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, base+"/visibility", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE visibility = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, base+"/visibility?bad=1", nil, f.adminCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("GET visibility bad query = %d, want 400", r.Code)
	}
	// Operator forbidden on mutating visibility
	if r := f.h.doJSON(t, http.MethodPut, base+"/visibility", map[string]any{"visibility": "public"}, f.opCookie, f.opHdr()); r.Code != http.StatusForbidden {
		t.Fatalf("op PUT visibility = %d, want 403", r.Code)
	}
	// Switch to public -> 200
	if r := f.h.doJSON(t, http.MethodPut, base+"/visibility", map[string]any{"visibility": "public"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK ||
		!strings.Contains(r.Body.String(), `"visibility":"public"`) {
		t.Fatalf("PUT visibility public = %d %s", r.Code, r.Body.String())
	}

	// Lexicon GET all & single doc
	if r := f.h.doJSON(t, http.MethodGet, base+"/lexicon", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"docs":[`) {
		t.Fatalf("GET lexicon = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodGet, base+"/lexicon?name=Memory.md", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"doc":{`) {
		t.Fatalf("GET lexicon single = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, base+"/lexicon", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE lexicon = %d, want 405", r.Code)
	}
	// Query/body name mismatch -> 400
	if r := f.h.doJSON(t, http.MethodPut, base+"/lexicon?name=Memory.md", map[string]any{"name": "AGENTS.md", "content": "x"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("lexicon name mismatch = %d, want 400", r.Code)
	}
	// Public Clean-Room violation -> 422
	badHome := "/home/" + "alice" + "/private.key"
	if r := f.h.doJSON(t, http.MethodPost, base+"/lexicon?name=Memory.md", map[string]any{"mode": "overwrite", "content": "leak " + badHome}, f.adminCookie, f.adminHdr()); r.Code != http.StatusUnprocessableEntity {
		t.Fatalf("clean-room violation = %d %s, want 422", r.Code, r.Body.String())
	}
	// Clean update -> 200
	if r := f.h.doJSON(t, http.MethodPut, base+"/lexicon", map[string]any{"name": "Memory.md", "mode": "overwrite", "content": "# Clean Memory\n"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("clean lexicon update = %d %s", r.Code, r.Body.String())
	}

	// Cartridges GET -> non-nil arrays
	if r := f.h.doJSON(t, http.MethodGet, base+"/cartridges", nil, f.opCookie, nil); r.Code != http.StatusOK ||
		!strings.Contains(r.Body.String(), `"cartridges":[`) || !strings.Contains(r.Body.String(), `"active_cartridges":[]`) {
		t.Fatalf("GET cartridges = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPut, base+"/cartridges", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT cartridges = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, base+"/cartridges/custom-1", nil, f.adminCookie, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET cartridge item = %d, want 405", r.Code)
	}
	// Ambiguous POST -> 400
	if r := f.h.doJSON(t, http.MethodPost, base+"/cartridges", map[string]any{"id": "c-1"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("ambiguous cartridge POST = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, base+"/cartridges", map[string]any{"action": "create", "id": "c-1", "active": true}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("create with active = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, base+"/cartridges", map[string]any{"action": "toggle", "id": "c-1", "content": "x"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("toggle with content = %d, want 400", r.Code)
	}
	// Create custom cartridge (implicit action) -> 201
	if r := f.h.doJSON(t, http.MethodPost, base+"/cartridges", map[string]any{"id": "team-policy", "content": "# Team Policy\n"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusCreated {
		t.Fatalf("create custom cartridge = %d %s", r.Code, r.Body.String())
	}
	// Toggle custom cartridge active -> 200
	if r := f.h.doJSON(t, http.MethodPost, base+"/cartridges", map[string]any{"id": "team-policy", "active": true}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK ||
		!strings.Contains(r.Body.String(), `"team-policy"`) {
		t.Fatalf("toggle cartridge = %d %s", r.Code, r.Body.String())
	}
	// Delete built-in cartridge -> 409
	if r := f.h.doJSON(t, http.MethodDelete, base+"/cartridges/docker-first", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusConflict {
		t.Fatalf("delete built-in cartridge = %d, want 409", r.Code)
	}
	// Delete custom cartridge -> 200
	if r := f.h.doJSON(t, http.MethodDelete, base+"/cartridges/team-policy", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("delete custom cartridge = %d %s", r.Code, r.Body.String())
	}

	// Nodes GET -> non-nil []
	if r := f.h.doJSON(t, http.MethodGet, base+"/nodes", nil, f.opCookie, nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"nodes":[]`) {
		t.Fatalf("GET nodes = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPut, base+"/nodes", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT nodes = %d, want 405", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodGet, base+"/nodes/n1", nil, f.adminCookie, nil); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET node item = %d, want 405", r.Code)
	}
	// Assign TIER_3 node -> 200, relax to TIER_2 without approval -> 409, with approval -> 200
	if r := f.h.doJSON(t, http.MethodPost, base+"/nodes", map[string]any{"node_id": "edge-1", "autonomy_tier": "TIER_3_SUPERVISED"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("assign node = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodPost, base+"/nodes", map[string]any{"node_id": "edge-1", "autonomy_tier": "TIER_2_WORKSPACE_JAIL"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusConflict {
		t.Fatalf("relax tier without approval = %d, want 409", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, base+"/nodes", map[string]any{"node_id": "edge-1", "autonomy_tier": "TIER_2_WORKSPACE_JAIL", "approval_id": "apr-valid-1"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("relax tier with approval = %d %s", r.Code, r.Body.String())
	}
	if r := f.h.doJSON(t, http.MethodDelete, base+"/nodes/edge-1", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusOK {
		t.Fatalf("delete node = %d %s", r.Code, r.Body.String())
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, http.ErrBodyReadAfterClose }

func TestStage6CoverageBranches(t *testing.T) {
	f := newStage6APIFixture(t, true)
	const base = "/api/v2/projects/proj-cov"

	// Direct helper edge coverage
	if _, err := readStage6Body(&http.Request{}); err != nil {
		t.Fatalf("nil body readStage6Body: %v", err)
	}
	if _, err := readStage6Body(&http.Request{Body: http.NoBody}); err != nil {
		t.Fatalf("NoBody readStage6Body: %v", err)
	}
	reqLarge := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(make([]byte, maxJSONBytes+1)))
	if _, err := readStage6Body(reqLarge); !errors.Is(err, errStage6BodyTooLarge) {
		t.Fatalf("oversize readStage6Body = %v, want errStage6BodyTooLarge", err)
	}
	reqErr := httptest.NewRequest(http.MethodPost, "/", errReader{})
	if _, err := readStage6Body(reqErr); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("errReader readStage6Body = %v, want ErrInvalidInput", err)
	}
	if err := decodeStage6JSON(&http.Request{}, &struct{}{}, true); err != nil {
		t.Fatalf("nil body allowEmpty: %v", err)
	}
	if err := decodeStage6JSON(&http.Request{}, &struct{}{}, false); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("nil body !allowEmpty = %v", err)
	}
	if _, err := parseStrictStage6Query("a=1\x00", "a"); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("control query = %v", err)
	}
	if _, err := parseStage6Limit("1\x00"); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("control limit = %v", err)
	}
	if _, err := parseStrictStage6Query("%ZZ", "a"); !errors.Is(err, stage6svc.ErrInvalidInput) {
		t.Fatalf("bad percent query = %v", err)
	}
	// rejectStage6Method with MCP header -> 401
	wMCP := httptest.NewRecorder()
	rMCP := httptest.NewRequest(http.MethodDelete, "/api/v2/blueprints", nil)
	rMCP.Header.Set("X-Synapse-MCP-Key", "k")
	f.h.server.rejectStage6Method(wMCP, rMCP, http.MethodGet)
	if wMCP.Code != http.StatusUnauthorized {
		t.Fatalf("rejectStage6Method MCP = %d, want 401", wMCP.Code)
	}

	// Blueprints, playbooks, webhooks, system-update invalid query/limit/JSON/404 paths
	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/v2/blueprints?project_id=BAD!", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/playbooks?bad=1", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/playbooks?limit=0", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/playbooks?project_id=BAD!", nil, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/playbooks", "{bad", http.StatusBadRequest},
		{http.MethodGet, "/api/v2/playbooks/no-such-pb", nil, http.StatusNotFound},
		{http.MethodGet, "/api/v2/playbooks/no-such-pb?bad=1", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/playbooks/no-such-pb?limit=0", nil, http.StatusBadRequest},
		{http.MethodPut, "/api/v2/playbooks/pb-x", "{bad", http.StatusBadRequest},
		{http.MethodPost, "/api/v2/playbooks/pb-x/run", "{bad", http.StatusBadRequest},
		{http.MethodPost, "/api/v2/playbooks/no-such-pb/run", map[string]any{}, http.StatusNotFound},
		{http.MethodPost, "/api/v2/playbooks/no-such-pb/webhook/rotate", map[string]any{}, http.StatusNotFound},
		{http.MethodPost, "/api/v2/playbooks/webhook", `{"playbook_id":""}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/playbooks/webhook", `{}`, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/system-update?bad=1", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/system-update?limit=0", nil, http.StatusBadRequest},
		{http.MethodGet, "/api/v2/system-update?project_id=BAD!", nil, http.StatusBadRequest},
		{http.MethodPost, "/api/v2/system-update", "{bad", http.StatusBadRequest},
		{http.MethodPost, "/api/v2/system-update", map[string]any{"action": "apply", "plan_id": "missing", "stage": "canary", "approval_id": "apr-valid-1"}, http.StatusNotFound},
		{http.MethodGet, base + "/lexicon?bad=1", nil, http.StatusBadRequest},
		{http.MethodGet, base + "/lexicon?name=Nope.md", nil, http.StatusBadRequest},
		{http.MethodPut, base + "/lexicon?bad=1", map[string]any{"content": "x"}, http.StatusBadRequest},
		{http.MethodPut, base + "/lexicon", "{bad", http.StatusBadRequest},
		{http.MethodPut, base + "/lexicon", map[string]any{"name": "Nope.md", "content": "x"}, http.StatusBadRequest},
		{http.MethodGet, base + "/cartridges?bad=1", nil, http.StatusBadRequest},
		{http.MethodPost, base + "/cartridges", "{bad", http.StatusBadRequest},
		{http.MethodDelete, base + "/cartridges/no-such-cart", nil, http.StatusNotFound},
		{http.MethodGet, base + "/nodes?bad=1", nil, http.StatusBadRequest},
		{http.MethodGet, base + "/nodes?limit=0", nil, http.StatusBadRequest},
		{http.MethodPost, base + "/nodes", "{bad", http.StatusBadRequest},
		{http.MethodPost, base + "/nodes", map[string]any{"node_id": "BAD!", "autonomy_tier": "TIER_2_WORKSPACE_JAIL"}, http.StatusBadRequest},
		{http.MethodDelete, base + "/nodes/no-such-node", nil, http.StatusNotFound},
		{http.MethodPut, base + "/visibility", "{bad", http.StatusBadRequest},
		{http.MethodPut, base + "/visibility", map[string]any{"visibility": "invalid"}, http.StatusBadRequest},
	} {
		r := f.h.doJSON(t, tc.method, tc.path, tc.body, f.adminCookie, f.adminHdr())
		if r.Code != tc.want {
			t.Fatalf("%s %s = %d %s, want %d", tc.method, tc.path, r.Code, r.Body.String(), tc.want)
		}
	}
	// Duplicate X-Synapse-Timestamp without signature -> 400
	reqTS := httptest.NewRequest(http.MethodPost, "/api/v2/playbooks/webhook", bytes.NewBufferString(`{"playbook_id":"pb-x"}`))
	reqTS.Header.Add("X-Synapse-Timestamp", "1")
	reqTS.Header.Add("X-Synapse-Timestamp", "2")
	recTS := httptest.NewRecorder()
	f.h.server.Handler().ServeHTTP(recTS, reqTS)
	if recTS.Code != http.StatusBadRequest {
		t.Fatalf("dup timestamp without sig = %d, want 400", recTS.Code)
	}
}

func TestStage6HardeningRegressions(t *testing.T) {
	f := newStage6APIFixture(t, true)

	// F-03: duplicate Authorization / X-Synapse-MCP-Key headers and bare Bearer rejected with 401
	for _, hdrs := range [][2]string{
		{"X-Synapse-MCP-Key", "k1"},
		{"Authorization", "Bearer"},
		{"Authorization", "Basic ok"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v2/blueprints", nil)
		req.AddCookie(f.adminCookie)
		if hdrs[0] == "Authorization" && hdrs[1] == "Basic ok" {
			req.Header.Add("Authorization", "Basic ok")
			req.Header.Add("Authorization", "Bearer sneaky")
		} else {
			req.Header.Add(hdrs[0], "")
			req.Header.Add(hdrs[0], hdrs[1])
		}
		rec := httptest.NewRecorder()
		f.h.server.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("header %v = %d, want 401", hdrs, rec.Code)
		}
	}

	// F-05: unauthenticated oversize POST /api/v2/playbooks/webhook without sig -> 401 (auth before body read)
	big := `{"playbook_id":"pb-x","data":"` + strings.Repeat("a", maxJSONBytes) + `"}`
	reqUnauthBig := httptest.NewRequest(http.MethodPost, "/api/v2/playbooks/webhook", bytes.NewBufferString(big))
	recUnauthBig := httptest.NewRecorder()
	f.h.server.Handler().ServeHTTP(recUnauthBig, reqUnauthBig)
	if recUnauthBig.Code != http.StatusUnauthorized {
		t.Fatalf("unauth oversize webhook = %d, want 401", recUnauthBig.Code)
	}

	// F-05: ForceQuery (?) rejected -> 400 in both session & HMAC modes
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook?", `{"playbook_id":"pb-x"}`, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("session webhook ForceQuery = %d, want 400", r.Code)
	}
	sigHdr := map[string]string{"X-Synapse-Signature": strings.Repeat("a", 64), "X-Synapse-Timestamp": "1700000000"}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook?", `{"playbook_id":"pb-x"}`, nil, sigHdr); r.Code != http.StatusBadRequest {
		t.Fatalf("hmac webhook ForceQuery = %d, want 400", r.Code)
	}

	// F-11: GET /api/v2/playbooks/webhook?bad=1 -> 400
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/playbooks/webhook?bad=1", nil, f.opCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("GET webhook query = %d, want 400", r.Code)
	}

	// F-09: reserved playbook ID "webhook" -> 400
	resPB := map[string]any{
		"id": "webhook", "name": "Reserved", "enabled": true,
		"steps": []map[string]any{{"id": "s1", "action": "noop_gate"}},
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks", resPB, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("reserved playbook id = %d, want 400", r.Code)
	}

	// F-07: session-mode nested payload.webhook_secret (including duplicate key) -> 400
	dupSecret := `{"playbook_id":"pb-x","payload":{"webhook_` + `secret":"x","webhook_` + `secret":"y"}}`
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", dupSecret, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("nested webhook_secret = %d, want 400", r.Code)
	}
	arrSecret := `{"playbook_id":"pb-x","payload":[{"nested":{"WEBHOOK_` + `SECRET":"x"}}]}`
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", arrSecret, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("array nested webhook_secret = %d, want 400", r.Code)
	}

	// X-Hub-Signature-256 valid & conflicting dual headers
	pb := map[string]any{
		"id": "pb-hub", "name": "Hub", "enabled": true,
		"steps": []map[string]any{{"id": "s1", "action": "noop_gate"}},
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks", pb, f.adminCookie, f.adminHdr()); r.Code != http.StatusCreated {
		t.Fatalf("create pb-hub = %d", r.Code)
	}
	rotRec := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/pb-hub/webhook/rotate", map[string]any{}, f.adminCookie, f.adminHdr())
	var rot struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rotRec.Body.Bytes(), &rot)
	ts := strconv.FormatInt(f.now.Unix(), 10)
	raw := []byte(`{"playbook_id":"pb-hub"}`)
	sig := signWebhookBody(rot.Secret, ts, raw)
	hubHdr := map[string]string{"X-Hub-Signature-256": "sha256=" + sig, "X-Synapse-Timestamp": ts}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(raw), nil, hubHdr); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mode":"stage6"`) {
		t.Fatalf("valid X-Hub-Signature-256 = %d %s", r.Code, r.Body.String())
	}
	conflictHdr := map[string]string{"X-Synapse-Signature": sig, "X-Hub-Signature-256": "sha256=" + strings.Repeat("b", 64), "X-Synapse-Timestamp": ts}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/playbooks/webhook", string(raw), nil, conflictHdr); r.Code != http.StatusUnauthorized {
		t.Fatalf("conflicting dual sig = %d, want 401", r.Code)
	}

	// Drift: system-update apply conflicting id vs plan_id -> 400
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/system-update", map[string]any{
		"action": "apply", "id": "p-a", "plan_id": "p-b", "stage": "canary", "approval_id": "apr-valid-1",
	}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("conflicting id/plan_id = %d, want 400", r.Code)
	}

	// Drift: lexicon blank ?name= -> 400
	if r := f.h.doJSON(t, http.MethodGet, "/api/v2/projects/proj-ok/lexicon?name=", nil, f.adminCookie, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("GET lexicon blank name = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPut, "/api/v2/projects/proj-ok/lexicon?name=", map[string]any{"content": "x"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("PUT lexicon blank name = %d, want 400", r.Code)
	}

	// F-08: invalid project_id on cartridge create/delete -> 400 (auth-first -> 401)
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/projects/BAD!/cartridges", map[string]any{"id": "c1", "content": "x"}, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth bad project_id = %d, want 401", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodPost, "/api/v2/projects/BAD!/cartridges", map[string]any{"id": "c1", "content": "x"}, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("cartridge create bad project_id = %d, want 400", r.Code)
	}
	if r := f.h.doJSON(t, http.MethodDelete, "/api/v2/projects/BAD!/cartridges/c1", nil, f.adminCookie, f.adminHdr()); r.Code != http.StatusBadRequest {
		t.Fatalf("cartridge delete bad project_id = %d, want 400", r.Code)
	}

	// Direct jsonContainsKeyTokenStream error branches
	for _, bad := range []string{`{`, `}`, `{1:2}`} {
		if _, err := jsonContainsKeyTokenStream([]byte(bad), "webhook_secret"); err == nil {
			t.Fatalf("expected error for malformed JSON %q", bad)
		}
	}
}
