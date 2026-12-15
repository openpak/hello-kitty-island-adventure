package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) *server {
	t.Helper()
	s, err := newServer(newMemStore(), "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func serve(s *server, host, target string, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(http.MethodGet, target, nil)
	} else {
		r = httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	}
	r.Host = host
	s.ServeHTTP(w, r)
	return w
}

const (
	gwHost     = "shlax276jb.execute-api.us-east-1.amazonaws.com"
	supHost    = "gkbkwtb0ad.execute-api.us-east-1.amazonaws.com"
	sampleAlloc = `{"expiration_time_seconds":300,"data":{"app":"hkia","scope":"switch","data":"eyJSb29tSWQiOiJyb29tLTEyMyIsIlJlZ2lvbiI6ImV1In0=","data-type":{"type-name":"Sunblink.GameSession.PhotonGameSessionInviteCodeData","use-common-suffix":true}}}`
)

func TestUnknownHostRejected(t *testing.T) {
	w := serve(testServer(t), "evil.example.com", "/prod/servers/settings", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown host: %d", w.Code)
	}
}

func TestStagePrefixesRoute(t *testing.T) {
	s := testServer(t)
	for _, target := range []string{"/live/servers/settings", "/prod/servers/settings", "/servers/settings"} {
		w := serve(s, supHost, target, "")
		if w.Code != 200 {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
	// minsc answers too: it is the fourth first-party host.
	if w := serve(s, "minsc.sunblink.io", "/prod/invitecode/allocate", sampleAlloc); w.Code != 200 {
		t.Errorf("minsc allocate: %d", w.Code)
	}
}

func TestInviteRoundTrip(t *testing.T) {
	s := testServer(t)
	w := serve(s, gwHost, "/prod/invitecode/allocate", sampleAlloc)
	if w.Code != http.StatusOK {
		t.Fatalf("allocate: %d %q", w.Code, w.Body.String())
	}
	var got inviteCodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("allocate json: %v %q", err, w.Body.String())
	}
	if got.HumanReadableCode == "" || len(got.HumanReadableCode) >= 16 {
		t.Fatalf("bad human_readable_code: %q", got.HumanReadableCode)
	}
	if got.ID == "" {
		t.Fatalf("missing id: %q", w.Body.String())
	}
	if _, err := time.Parse(time.RFC3339Nano, got.ServerTimeUTC); err != nil {
		t.Fatalf("bad server-time-utc %q: %v", got.ServerTimeUTC, err)
	}

	// Resolve with lowercase code and real OpenAPI query params.
	w = serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code="+strings.ToLower(got.HumanReadableCode)+"&app=hkia&scope=switch", "")
	if w.Code != http.StatusOK {
		t.Fatalf("resolve: %d %q", w.Code, w.Body.String())
	}
	var resolved inviteData
	if err := json.Unmarshal(w.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("resolve json: %v %q", err, w.Body.String())
	}
	if _, err := time.Parse(time.RFC3339Nano, resolved.ServerTimeUTC); err != nil {
		t.Fatalf("resolve bad server-time-utc %q: %v", resolved.ServerTimeUTC, err)
	}
	if resolved.App != "hkia" || resolved.Scope != "switch" {
		t.Fatalf("resolve app/scope mismatch: %+v", resolved)
	}
	if string(resolved.Data) != `"eyJSb29tSWQiOiJyb29tLTEyMyIsIlJlZ2lvbiI6ImV1In0="` {
		t.Fatalf("resolve data mismatch: %s", string(resolved.Data))
	}
	if resolved.DataType == nil || resolved.DataType.TypeName != "Sunblink.GameSession.PhotonGameSessionInviteCodeData" || !resolved.DataType.UseCommonSuffix {
		t.Fatalf("resolve data-type mismatch: %+v", resolved.DataType)
	}

	// Scope mismatch must not resolve.
	if w := serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code="+got.HumanReadableCode+"&app=hkia&scope=apple", ""); w.Code != http.StatusNotFound {
		t.Fatalf("wrong scope resolved: %d", w.Code)
	}
	// Unknown code returns 404.
	if w := serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code=NOPE99&app=hkia&scope=switch", ""); w.Code != http.StatusNotFound {
		t.Fatalf("resolve unknown: %d", w.Code)
	}
	// Dispose using real OpenAPI query params.
	if w := serve(s, gwHost, "/prod/invitecode/dispose?id="+got.ID+"&human-readable-code="+got.HumanReadableCode+"&app=hkia&scope=switch", ""); w.Code != http.StatusOK {
		t.Fatalf("dispose: %d", w.Code)
	}
	if w := serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code="+got.HumanReadableCode+"&app=hkia&scope=switch", ""); w.Code != http.StatusNotFound {
		t.Fatalf("resolve after dispose: %d", w.Code)
	}
}

func TestInviteDisposeByID(t *testing.T) {
	s := testServer(t)
	w := serve(s, gwHost, "/prod/invitecode/allocate", sampleAlloc)
	var got inviteCodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.ID == "" {
		t.Fatalf("allocate: %d %q", w.Code, w.Body.String())
	}
	if w := serve(s, gwHost, "/prod/invitecode/dispose?id="+got.ID, ""); w.Code != http.StatusOK {
		t.Fatalf("dispose by id: %d", w.Code)
	}
	if w := serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code="+got.HumanReadableCode, ""); w.Code != http.StatusNotFound {
		t.Fatalf("resolve after dispose by id: %d", w.Code)
	}
}

func TestInviteCodesExpire(t *testing.T) {
	s, err := newServer(newMemStore(), "", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	w := serve(s, gwHost, "/prod/invitecode/allocate", "")
	var got inviteCodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.HumanReadableCode == "" {
		t.Fatalf("allocate: %d %q", w.Code, w.Body.String())
	}
	time.Sleep(5 * time.Millisecond)
	if w := serve(s, gwHost, "/prod/invitecode/resolve?human-readable-code="+got.HumanReadableCode, ""); w.Code != http.StatusNotFound {
		t.Fatalf("expired code still resolves: %d", w.Code)
	}
}

func TestSaveRoundTrip(t *testing.T) {
	s := testServer(t)
	payload := `{"slot":1,"data":"aGVsbG8="}`
	if w := serve(s, "minsc.sunblink.io", "/prod/savegames/upload", payload); w.Code != 200 {
		t.Fatalf("upload: %d", w.Code)
	}
	if w := serve(s, "minsc.sunblink.io", "/prod/savegames/get", ""); w.Code != 200 || w.Body.String() != payload {
		t.Fatalf("get: %d %q", w.Code, w.Body.String())
	}
	if w := serve(s, "minsc.sunblink.io", "/prod/savegames/query", ""); w.Code != 200 {
		t.Fatalf("query: %d", w.Code)
	}
	if w := serve(s, "minsc.sunblink.io", "/prod/savegames/delete", ""); w.Code != 200 {
		t.Fatalf("delete: %d", w.Code)
	}
}

func TestUnknownRouteIsEmptyJSON(t *testing.T) {
	s := testServer(t)
	for _, p := range []string{"/prod/support/send-device-logs", "/live/applications/hkia/events", "/prod/something/new"} {
		w := serve(s, supHost, p, `{"a":1}`)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "{}" {
			t.Errorf("%s: %d %q", p, w.Code, w.Body.String())
		}
	}
}

func TestHealth(t *testing.T) {
	s := testServer(t)
	w := httptest.NewRecorder()
	s.health(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var h struct {
		Status string `json:"status"`
		Photon string `json:"photon"`
		UGS    string `json:"ugs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil || h.Status != "ok" {
		t.Fatalf("health: %q", w.Body.String())
	}
	if h.Photon == "" || h.UGS == "" {
		t.Fatalf("health omits transports: %q", w.Body.String())
	}
}
