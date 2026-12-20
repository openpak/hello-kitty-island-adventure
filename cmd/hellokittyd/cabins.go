package main

// Sunblink.Backend.CabinsService v1 API (added in HKIA v3.x / verified on
// v3.1.8 `010027901C89C800`, served on https://minoc.sunblink.io/prod/cabins):
//
//   GET  /prod/cabins/v1/checkHealth
//   POST /prod/cabins/v1/screenshots/prepare
//   PUT  /prod/cabins/v1/screenshots/upload/{id}?token=...
//   GET  /prod/cabins/v1/screenshots/{id}
//   POST /prod/cabins/v1/layouts/create
//   POST /prod/cabins/v1/layouts/getByCode
//   POST /prod/cabins/v1/layouts/listByIds
//   POST /prod/cabins/v1/layouts/copy
//   POST /prod/cabins/v1/layouts/updateOwned
//   POST /prod/cabins/v1/layouts/deleteOwned
//   POST /prod/cabins/v1/layouts/reportByCode
//
// Requests from the game's CabinsService SDK are signed with a save-local
// Ed25519 keypair: `x-public-key` (base64 32-byte pubkey) and `x-signature`
// (base64 64-byte Ed25519 signature over the raw request body).

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxCabinScreenshotBytes = 4 << 20 // 4 MiB per JPEG/PNG screenshot or thumbnail
	maxCabinBatchIDs        = 100
	defaultCabinsBaseURL    = "https://minoc.sunblink.io/prod/cabins"
)

var allowedScreenshotContentTypes = map[string]bool{
	"image/jpeg": true,
	"image/jpg":  true,
	"image/png":  true,
	"image/webp": true,
}

type cabinScreenshotRecord struct {
	id          int64
	ownerPubKey string
	contentType string
	uploadToken string
	data        []byte
	uploaded    bool
	createdAt   time.Time
}

type cabinLayoutRecord struct {
	id           int64
	shareCode    string
	ownerPubKey  string
	layoutTitle  string
	appVersion   string
	dlcs         []string
	floorplanID  int
	model        string
	platform     int
	screenshotID int64
	thumbnailID  int64
	tags         []string
	visitors     []string
	copyCount    int64
	moderated    bool
	createdAt    time.Time
}

type prepareScreenshotV1Request struct {
	ContentType   string `json:"content_type"`
	ContentLength int    `json:"content_length"`
}

type screenshotUploadV1 struct {
	ScreenshotID int64  `json:"screenshot_id"`
	UploadURL    string `json:"upload_url"`
}

type prepareScreenshotV1Response struct {
	ScreenshotUpload screenshotUploadV1 `json:"screenshot_upload"`
}

type createLayoutV1Request struct {
	AppVersion     string     `json:"app_version"`
	AvailableAfter *time.Time `json:"available_after,omitempty"`
	Dlcs           []string   `json:"dlcs"`
	FloorplanID    int        `json:"floorplan_id"`
	Model          string     `json:"model"`
	Name           string     `json:"name"`
	Platform       *int       `json:"platform"`
	ScreenshotID   int64      `json:"screenshot_id"`
	Tags           []string   `json:"tags"`
	ThumbnailID    int64      `json:"thumbnail_id"`
	Visitors       []string   `json:"visitors"`
}

type layoutV1 struct {
	ID            int64    `json:"id"`
	AppVersion    string   `json:"app_version"`
	Dlcs          []string `json:"dlcs"`
	FloorplanID   int      `json:"floorplan_id"`
	Model         string   `json:"model"`
	Platform      int      `json:"platform"`
	ScreenshotURL string   `json:"screenshot_url"`
	ShareCode     string   `json:"share_code"`
	Tags          []string `json:"tags"`
	ThumbnailURL  string   `json:"thumbnail_url"`
	Visitors      []string `json:"visitors"`
}

type createLayoutV1Response struct {
	Layout layoutV1 `json:"layout"`
}

type getLayoutByCodeV1Request struct {
	Code string `json:"code"`
}

type getLayoutByCodeV1Response struct {
	Layout layoutV1 `json:"layout"`
}

type listLayoutsByIdsV1Request struct {
	Ids []int64 `json:"ids"`
}

type getLayoutsV1Response struct {
	Layouts []layoutV1 `json:"layouts"`
}

type copyLayoutV1Request struct {
	LayoutID int64  `json:"layout_id"`
	Name     string `json:"name"`
}

type updateOwnedLayoutV1Request struct {
	LayoutID int64  `json:"layout_id"`
	Name     string `json:"name"`
}

type deleteOwnedLayoutV1Request struct {
	LayoutID int64 `json:"layout_id"`
}

type reportLayoutV1Request struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

func newUploadToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func newCabinShareCode() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	for i, v := range b {
		b[i] = codeAlphabet[v%uint8(len(codeAlphabet))]
	}
	return string(b[:])
}

// verifyCabinSignature validates the Ed25519 x-public-key / x-signature header
// pair sent by Sunblink.Backend.CabinsService.Client.ApiClient.ApplySigning.
// Returns (normalizedPubKeyB64, ok). When requireSig is false, requests with
// no signature headers are accepted with an empty pubkey, while any provided
// signature must still be cryptographically valid.
func verifyCabinSignature(r *http.Request, body []byte, requireSig bool) (string, bool) {
	pubB64 := strings.TrimSpace(r.Header.Get("x-public-key"))
	sigB64 := strings.TrimSpace(r.Header.Get("x-signature"))
	if pubB64 == "" && sigB64 == "" {
		return "", !requireSig
	}
	if pubB64 == "" || sigB64 == "" {
		return "", false
	}
	pub, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return "", false
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", false
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), body, sig) {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(pub), true
}

func (s *server) cabinsBaseURL(r *http.Request) string {
	if s.cabinsPublicBase != "" {
		return strings.TrimRight(s.cabinsPublicBase, "/")
	}
	if r != nil && r.Host != "" {
		return "https://" + r.Host + "/prod/cabins"
	}
	return defaultCabinsBaseURL
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (s *server) toLayoutV1(r *http.Request, rec cabinLayoutRecord) layoutV1 {
	base := s.cabinsBaseURL(r)
	return layoutV1{
		ID:            rec.id,
		AppVersion:    rec.appVersion,
		Dlcs:          nonNilStrings(rec.dlcs),
		FloorplanID:   rec.floorplanID,
		Model:         rec.model,
		Platform:      rec.platform,
		ScreenshotURL: base + "/v1/screenshots/" + strconv.FormatInt(rec.screenshotID, 10),
		ShareCode:     rec.shareCode,
		Tags:          nonNilStrings(rec.tags),
		ThumbnailURL:  base + "/v1/screenshots/" + strconv.FormatInt(rec.thumbnailID, 10),
		Visitors:      nonNilStrings(rec.visitors),
	}
}

func (s *server) handleCabins(w http.ResponseWriter, r *http.Request, subPath string, body []byte) {
	switch {
	case subPath == "v1/checkHealth":
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	case subPath == "v1/screenshots/prepare":
		s.cabinPrepareScreenshot(w, r, body)
	case strings.HasPrefix(subPath, "v1/screenshots/upload/"):
		s.cabinUploadScreenshot(w, r, strings.TrimPrefix(subPath, "v1/screenshots/upload/"), body)
	case strings.HasPrefix(subPath, "v1/screenshots/"):
		s.cabinGetScreenshot(w, r, strings.TrimPrefix(subPath, "v1/screenshots/"))
	case subPath == "v1/layouts/create":
		s.cabinCreateLayout(w, r, body)
	case subPath == "v1/layouts/getByCode":
		s.cabinGetLayoutByCode(w, r, body)
	case subPath == "v1/layouts/listByIds":
		s.cabinListLayoutsByIds(w, r, body)
	case subPath == "v1/layouts/copy":
		s.cabinCopyLayout(w, r, body)
	case subPath == "v1/layouts/updateOwned":
		s.cabinUpdateOwnedLayout(w, r, body)
	case subPath == "v1/layouts/deleteOwned":
		s.cabinDeleteOwnedLayout(w, r, body)
	case subPath == "v1/layouts/reportByCode":
		s.cabinReportLayoutByCode(w, r, body)
	default:
		logRequest(r, body)
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

func (s *server) cabinPrepareScreenshot(w http.ResponseWriter, r *http.Request, body []byte) {
	pubKey, ok := verifyCabinSignature(r, body, false)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req prepareScreenshotV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	ct := strings.ToLower(strings.TrimSpace(req.ContentType))
	if ct == "" {
		ct = "image/jpeg"
	}
	if !allowedScreenshotContentTypes[ct] {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported content_type"})
		return
	}
	if req.ContentLength < 0 || req.ContentLength > maxCabinScreenshotBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "screenshot too large"})
		return
	}

	ctx, cancel := dbCtx()
	defer cancel()
	token := newUploadToken()
	id, err := s.db.prepareCabinScreenshot(ctx, pubKey, ct, token)
	if err != nil {
		log.Printf("[hellokitty] cabin prepare screenshot failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	uploadURL := s.cabinsBaseURL(r) + "/v1/screenshots/upload/" + strconv.FormatInt(id, 10) + "?token=" + token
	log.Printf("[hellokitty] cabin screenshot prepared id=%d ct=%s expected=%dB", id, ct, req.ContentLength)
	writeJSON(w, http.StatusOK, prepareScreenshotV1Response{
		ScreenshotUpload: screenshotUploadV1{
			ScreenshotID: id,
			UploadURL:    uploadURL,
		},
	})
}

func (s *server) cabinUploadScreenshot(w http.ResponseWriter, r *http.Request, idStr string, body []byte) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid screenshot id"})
		return
	}
	if len(body) == 0 || len(body) > maxCabinScreenshotBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "invalid screenshot payload size"})
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	ctx, cancel := dbCtx()
	defer cancel()
	rec, found, err := s.db.getCabinScreenshot(ctx, id)
	if err != nil {
		log.Printf("[hellokitty] cabin screenshot lookup failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "screenshot not found"})
		return
	}
	if rec.uploadToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(rec.uploadToken)) != 1 {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "invalid upload token"})
		return
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if !allowedScreenshotContentTypes[ct] {
		ct = rec.contentType
	}
	if err := s.db.storeCabinScreenshotData(ctx, id, ct, body); err != nil {
		log.Printf("[hellokitty] cabin screenshot store failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	log.Printf("[hellokitty] cabin screenshot uploaded id=%d %dB", id, len(body))
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *server) cabinGetScreenshot(w http.ResponseWriter, r *http.Request, idStr string) {
	id, err := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rec, found, err := s.db.getCabinScreenshot(ctx, id)
	if err != nil {
		log.Printf("[hellokitty] cabin screenshot get failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !found || !rec.uploaded || len(rec.data) == 0 {
		http.NotFound(w, r)
		return
	}
	ct := rec.contentType
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	w.Write(rec.data)
}

func (s *server) cabinCreateLayout(w http.ResponseWriter, r *http.Request, body []byte) {
	pubKey, ok := verifyCabinSignature(r, body, true)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req createLayoutV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if req.Model == "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"code":   "LAYOUT_UNPROCESSABLE_OTHER",
			"detail": "model is required",
		})
		return
	}
	if req.AvailableAfter != nil && req.AvailableAfter.After(time.Now().UTC().Add(5*time.Minute)) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"code":   "LAYOUT_UNPROCESSABLE_IN_FUTURE",
			"detail": "available_after is in the future",
		})
		return
	}
	platform := 0
	if req.Platform != nil {
		platform = *req.Platform
	}
	rec := cabinLayoutRecord{
		ownerPubKey:  pubKey,
		layoutTitle:  req.Name,
		appVersion:   req.AppVersion,
		dlcs:         nonNilStrings(req.Dlcs),
		floorplanID:  req.FloorplanID,
		model:        req.Model,
		platform:     platform,
		screenshotID: req.ScreenshotID,
		thumbnailID:  req.ThumbnailID,
		tags:         nonNilStrings(req.Tags),
		visitors:     nonNilStrings(req.Visitors),
	}

	ctx, cancel := dbCtx()
	defer cancel()
	var created cabinLayoutRecord
	var err error
	for i := 0; i < 16; i++ {
		rec.shareCode = newCabinShareCode()
		var inserted bool
		created, inserted, err = s.db.createCabinLayout(ctx, rec)
		if err != nil {
			log.Printf("[hellokitty] cabin create layout failed: %v", err)
			http.Error(w, "storage unavailable", http.StatusInternalServerError)
			return
		}
		if inserted {
			log.Printf("[hellokitty] cabin layout created id=%d code=%s owner=%s model=%dB",
				created.id, tag(created.shareCode), tag(created.ownerPubKey), len(created.model))
			writeJSON(w, http.StatusOK, createLayoutV1Response{Layout: s.toLayoutV1(r, created)})
			return
		}
	}
	http.Error(w, "could not allocate share code", http.StatusInternalServerError)
}

func (s *server) cabinGetLayoutByCode(w http.ResponseWriter, r *http.Request, body []byte) {
	if _, ok := verifyCabinSignature(r, body, false); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req getLayoutByCodeV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	code := normCode(req.Code)
	if code == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "LAYOUT_NOT_FOUND"})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rec, found, err := s.db.getCabinLayoutByCode(ctx, code)
	if err != nil {
		log.Printf("[hellokitty] cabin getByCode failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "LAYOUT_NOT_FOUND"})
		return
	}
	if rec.moderated {
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "LAYOUT_MODERATED"})
		return
	}
	log.Printf("[hellokitty] cabin getByCode %s -> id=%d", tag(code), rec.id)
	writeJSON(w, http.StatusOK, getLayoutByCodeV1Response{Layout: s.toLayoutV1(r, rec)})
}

func (s *server) cabinListLayoutsByIds(w http.ResponseWriter, r *http.Request, body []byte) {
	if _, ok := verifyCabinSignature(r, body, false); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req listLayoutsByIdsV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	ids := req.Ids
	if len(ids) > maxCabinBatchIDs {
		ids = ids[:maxCabinBatchIDs]
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusOK, getLayoutsV1Response{Layouts: []layoutV1{}})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	recs, err := s.db.listCabinLayoutsByIDs(ctx, ids)
	if err != nil {
		log.Printf("[hellokitty] cabin listByIds failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	out := make([]layoutV1, 0, len(recs))
	for _, rec := range recs {
		if rec.moderated {
			continue
		}
		out = append(out, s.toLayoutV1(r, rec))
	}
	log.Printf("[hellokitty] cabin listByIds requested=%d returned=%d", len(ids), len(out))
	writeJSON(w, http.StatusOK, getLayoutsV1Response{Layouts: out})
}

func (s *server) cabinCopyLayout(w http.ResponseWriter, r *http.Request, body []byte) {
	if _, ok := verifyCabinSignature(r, body, false); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req copyLayoutV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if req.LayoutID <= 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "layout not found"})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	found, err := s.db.recordCabinLayoutCopy(ctx, req.LayoutID)
	if err != nil {
		log.Printf("[hellokitty] cabin copy failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "layout not found"})
		return
	}
	log.Printf("[hellokitty] cabin copy id=%d", req.LayoutID)
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *server) cabinUpdateOwnedLayout(w http.ResponseWriter, r *http.Request, body []byte) {
	pubKey, ok := verifyCabinSignature(r, body, true)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req updateOwnedLayoutV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	updated, err := s.db.updateOwnedCabinLayout(ctx, req.LayoutID, pubKey, req.Name)
	if err != nil {
		log.Printf("[hellokitty] cabin updateOwned failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !updated {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "layout not found"})
		return
	}
	log.Printf("[hellokitty] cabin updateOwned id=%d owner=%s", req.LayoutID, tag(pubKey))
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *server) cabinDeleteOwnedLayout(w http.ResponseWriter, r *http.Request, body []byte) {
	pubKey, ok := verifyCabinSignature(r, body, true)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req deleteOwnedLayoutV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	deleted, err := s.db.deleteOwnedCabinLayout(ctx, req.LayoutID, pubKey)
	if err != nil {
		log.Printf("[hellokitty] cabin deleteOwned failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "layout not found"})
		return
	}
	log.Printf("[hellokitty] cabin deleteOwned id=%d owner=%s", req.LayoutID, tag(pubKey))
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *server) cabinReportLayoutByCode(w http.ResponseWriter, r *http.Request, body []byte) {
	pubKey, ok := verifyCabinSignature(r, body, false)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid signature"})
		return
	}
	var req reportLayoutV1Request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	code := normCode(req.Code)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "code is required"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) > 512 {
		reason = reason[:512]
	}
	ctx, cancel := dbCtx()
	defer cancel()
	if err := s.db.recordCabinReport(ctx, code, pubKey, reason); err != nil {
		log.Printf("[hellokitty] cabin report failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	log.Printf("[hellokitty] cabin report code=%s reporter=%s", tag(code), tag(pubKey))
	writeJSON(w, http.StatusOK, map[string]any{})
}
