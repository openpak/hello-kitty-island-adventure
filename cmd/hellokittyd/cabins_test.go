package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const cabinsHost = "minoc.sunblink.io"

func genKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func serveSigned(s *server, method, target string, body []byte, pub ed25519.PublicKey, priv ed25519.PrivateKey) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	r.Host = cabinsHost
	r.Header.Set("Content-Type", "application/json")
	if pub != nil && priv != nil {
		sig := ed25519.Sign(priv, body)
		r.Header.Set("x-public-key", base64.StdEncoding.EncodeToString(pub))
		r.Header.Set("x-signature", base64.StdEncoding.EncodeToString(sig))
	}
	s.ServeHTTP(w, r)
	return w
}

func TestCabinsFullLifecycle(t *testing.T) {
	s := testServer(t)
	pub1, priv1 := genKeyPair(t)
	pub2, priv2 := genKeyPair(t)

	// 1. CheckHealth
	w := serveSigned(s, http.MethodGet, "/prod/cabins/v1/checkHealth", nil, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("checkHealth: %d %q", w.Code, w.Body.String())
	}

	// 2. Prepare + PUT upload screenshot and thumbnail
	prepBody := []byte(`{"content_type":"image/jpeg","content_length":12}`)
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/screenshots/prepare", prepBody, pub1, priv1)
	if w.Code != http.StatusOK {
		t.Fatalf("prepare screenshot: %d %q", w.Code, w.Body.String())
	}
	var shotPrep prepareScreenshotV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &shotPrep); err != nil {
		t.Fatalf("prepare json: %v", err)
	}
	if shotPrep.ScreenshotUpload.ScreenshotID <= 0 || !strings.HasPrefix(shotPrep.ScreenshotUpload.UploadURL, "https://minoc.sunblink.io/prod/cabins/v1/screenshots/upload/") {
		t.Fatalf("bad upload url: %+v", shotPrep.ScreenshotUpload)
	}

	u, err := url.Parse(shotPrep.ScreenshotUpload.UploadURL)
	if err != nil {
		t.Fatal(err)
	}
	// Wrong token rejected
	badPut := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPut, u.Path+"?token=wrong", strings.NewReader("FAKEJPEGDATA"))
	badReq.Host = cabinsHost
	badReq.Header.Set("Content-Type", "image/jpeg")
	s.ServeHTTP(badPut, badReq)
	if badPut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad upload token, got %d", badPut.Code)
	}

	// Valid PUT upload
	putW := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, u.RequestURI(), strings.NewReader("FAKEJPEGDATA"))
	putReq.Host = cabinsHost
	putReq.Header.Set("Content-Type", "image/jpeg")
	s.ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("upload screenshot: %d %q", putW.Code, putW.Body.String())
	}

	// Prepare + upload thumbnail
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/screenshots/prepare", prepBody, pub1, priv1)
	var thumbPrep prepareScreenshotV1Response
	json.Unmarshal(w.Body.Bytes(), &thumbPrep)
	tu, _ := url.Parse(thumbPrep.ScreenshotUpload.UploadURL)
	tPut := httptest.NewRecorder()
	tReq := httptest.NewRequest(http.MethodPut, tu.RequestURI(), strings.NewReader("FAKETHUMB"))
	tReq.Host = cabinsHost
	tReq.Header.Set("Content-Type", "image/jpeg")
	s.ServeHTTP(tPut, tReq)
	if tPut.Code != http.StatusOK {
		t.Fatalf("upload thumb: %d", tPut.Code)
	}

	// 3. CreateLayout without signature must fail (401)
	createReq := map[string]any{
		"app_version":   "3.1.8",
		"dlcs":          []string{"92e6e382-c5ff-a4b3-5b33-acc60ae9005a"},
		"floorplan_id":  4,
		"model":         "eyJpdGVtcyI6W119",
		"name":          "Cozy Seaside Room",
		"platform":      2,
		"screenshot_id": shotPrep.ScreenshotUpload.ScreenshotID,
		"tags":          []string{"11111111-1111-1111-1111-111111111111"},
		"thumbnail_id":  thumbPrep.ScreenshotUpload.ScreenshotID,
		"visitors":      []string{"22222222-2222-2222-2222-222222222222"},
	}
	createBody, _ := json.Marshal(createReq)
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/create", createBody, nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned create should be 401, got %d", w.Code)
	}

	// 4. Signed CreateLayout succeeds
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/create", createBody, pub1, priv1)
	if w.Code != http.StatusOK {
		t.Fatalf("signed create: %d %q", w.Code, w.Body.String())
	}
	var created createLayoutV1Response
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("create json: %v", err)
	}
	if created.Layout.ID <= 0 || len(created.Layout.ShareCode) != 8 {
		t.Fatalf("bad created layout: %+v", created.Layout)
	}

	// 5. Fetch screenshot URL returned in LayoutV1
	su, _ := url.Parse(created.Layout.ScreenshotURL)
	getShot := serve(s, cabinsHost, su.RequestURI(), "")
	if getShot.Code != http.StatusOK || getShot.Body.String() != "FAKEJPEGDATA" || getShot.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("get screenshot: %d ct=%q body=%q", getShot.Code, getShot.Header().Get("Content-Type"), getShot.Body.String())
	}

	// 6. GetLayoutByCode (case-insensitive)
	getBody, _ := json.Marshal(map[string]string{"code": strings.ToLower(created.Layout.ShareCode)})
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/getByCode", getBody, pub2, priv2)
	if w.Code != http.StatusOK {
		t.Fatalf("getByCode: %d %q", w.Code, w.Body.String())
	}
	var fetched getLayoutByCodeV1Response
	json.Unmarshal(w.Body.Bytes(), &fetched)
	if fetched.Layout.ID != created.Layout.ID || fetched.Layout.Model != "eyJpdGVtcyI6W119" || len(fetched.Layout.Dlcs) != 1 {
		t.Fatalf("getByCode mismatch: %+v", fetched.Layout)
	}

	// Unknown code returns 404 with LAYOUT_NOT_FOUND
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/getByCode", []byte(`{"code":"ZZZZZZZZ"}`), pub2, priv2)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "LAYOUT_NOT_FOUND") {
		t.Fatalf("unknown code: %d %q", w.Code, w.Body.String())
	}

	// 7. ListLayoutsByIds
	listBody, _ := json.Marshal(map[string]any{"ids": []int64{created.Layout.ID, 999999}})
	w = serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/listByIds", listBody, pub2, priv2)
	if w.Code != http.StatusOK {
		t.Fatalf("listByIds: %d %q", w.Code, w.Body.String())
	}
	var listed getLayoutsV1Response
	json.Unmarshal(w.Body.Bytes(), &listed)
	if len(listed.Layouts) != 1 || listed.Layouts[0].ID != created.Layout.ID {
		t.Fatalf("listByIds mismatch: %+v", listed.Layouts)
	}

	// 8. CopyLayout & ReportLayoutByCode
	copyBody, _ := json.Marshal(map[string]any{"layout_id": created.Layout.ID, "name": "My Copy"})
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/copy", copyBody, pub2, priv2); w.Code != http.StatusOK {
		t.Fatalf("copy: %d %q", w.Code, w.Body.String())
	}
	repBody, _ := json.Marshal(map[string]any{"code": created.Layout.ShareCode, "reason": "test"})
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/reportByCode", repBody, pub2, priv2); w.Code != http.StatusOK {
		t.Fatalf("report: %d %q", w.Code, w.Body.String())
	}

	// 9. UpdateOwned / DeleteOwned enforce Ed25519 owner pubkey
	updBody, _ := json.Marshal(map[string]any{"layout_id": created.Layout.ID, "name": "Renamed"})
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/updateOwned", updBody, pub2, priv2); w.Code != http.StatusNotFound {
		t.Fatalf("non-owner updateOwned should be 404, got %d", w.Code)
	}
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/updateOwned", updBody, pub1, priv1); w.Code != http.StatusOK {
		t.Fatalf("owner updateOwned: %d %q", w.Code, w.Body.String())
	}

	delBody, _ := json.Marshal(map[string]any{"layout_id": created.Layout.ID})
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/deleteOwned", delBody, pub2, priv2); w.Code != http.StatusNotFound {
		t.Fatalf("non-owner deleteOwned should be 404, got %d", w.Code)
	}
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/deleteOwned", delBody, pub1, priv1); w.Code != http.StatusOK {
		t.Fatalf("owner deleteOwned: %d %q", w.Code, w.Body.String())
	}

	// Gone after delete
	if w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/getByCode", getBody, pub1, priv1); w.Code != http.StatusNotFound {
		t.Fatalf("deleted layout still found: %d", w.Code)
	}
}

func TestCabinsFutureAvailableAfterRejected(t *testing.T) {
	s := testServer(t)
	pub, priv := genKeyPair(t)
	future := time.Now().UTC().Add(2 * time.Hour)
	body, _ := json.Marshal(map[string]any{
		"app_version":     "3.1.8",
		"available_after": future,
		"dlcs":            []string{},
		"floorplan_id":    1,
		"model":           "abc",
		"name":            "Future Cabin",
		"platform":        2,
		"screenshot_id":   1,
		"tags":            []string{},
		"thumbnail_id":    2,
		"visitors":        []string{},
	})
	w := serveSigned(s, http.MethodPost, "/prod/cabins/v1/layouts/create", body, pub, priv)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "LAYOUT_UNPROCESSABLE_IN_FUTURE") {
		t.Fatalf("expected 422 LAYOUT_UNPROCESSABLE_IN_FUTURE, got %d %q", w.Code, w.Body.String())
	}
}
