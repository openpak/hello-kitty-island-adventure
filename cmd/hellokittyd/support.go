package main

// Sunblink.Backend.SupportService (gkbkwtb0ad.execute-api.us-east-1.amazonaws.com/prod)
// and Sunblink.Backend.Analytics (61cg23vc38.execute-api.us-east-1.amazonaws.com/live):
//
//   POST /prod/support/send-device-logs
//     Reply: {"human_readable_log_id":"LOG-ABCDEFGH"} (required by SendDeviceLogsResponse)
//
//   POST /prod/support/offer-save-data
//     Body:  {"private-api-key":"...","payload":{"mode":"SaveState"|"ItemGrant","data":"..."}}
//     Reply: {"human_readable_code":"S1ABCDEF"} (SupportService.CanBeLoadCode requires "S1" prefix)
//
//   POST /prod/support/claim-save-data
//     Body:  {"human_readable_code":"S1ABCDEF"}
//     Reply: {"payload":{"mode":"SaveState"|"ItemGrant","data":"..."}} (or 404)
//
//   POST /live/applications/{applicationId}/events
//     Body:  {"events":[...]}
//     Reply: {"FailedRecordCount":0,"Events":[],"Total":<N>} (GameEventSuccessResponse)

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"
)

const supportOfferTTL = 24 * time.Hour

type supportSavePayload struct {
	Mode string `json:"mode,omitempty"`
	Data string `json:"data,omitempty"`
}

type offerSaveDataRequest struct {
	PrivateAPIKey string              `json:"private-api-key,omitempty"`
	Payload       *supportSavePayload `json:"payload,omitempty"`
}

type offerSaveDataResponse struct {
	HumanReadableCode string `json:"human_readable_code"`
}

type claimSaveDataRequest struct {
	HumanReadableCode string `json:"human_readable_code"`
}

type claimSaveDataResponse struct {
	Payload *supportSavePayload `json:"payload,omitempty"`
}

type sendDeviceLogsResponse struct {
	HumanReadableLogID string `json:"human_readable_log_id"`
}

type supportOfferRecord struct {
	code    string
	mode    string
	data    string
	expires time.Time
}

func newSupportCode() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	for i, v := range b {
		b[i] = codeAlphabet[v%uint8(len(codeAlphabet))]
	}
	// SupportService.CanBeLoadCode checks StartsWith("S1").
	return "S1" + string(b[:])
}

func newDeviceLogID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	for i, v := range b {
		b[i] = codeAlphabet[v%uint8(len(codeAlphabet))]
	}
	return "LOG-" + string(b[:])
}

func (s *server) supportSendDeviceLogs(w http.ResponseWriter, r *http.Request, body []byte) {
	logID := newDeviceLogID()
	log.Printf("[hellokitty] support send-device-logs host=%s len=%d -> %s", r.Host, len(body), tag(logID))
	writeJSON(w, http.StatusOK, sendDeviceLogsResponse{HumanReadableLogID: logID})
}

func (s *server) supportOfferSaveData(w http.ResponseWriter, r *http.Request, body []byte) {
	var req offerSaveDataRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
	}
	if req.Payload == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "payload is required"})
		return
	}
	mode := req.Payload.Mode
	if mode == "" {
		mode = "SaveState"
	}
	ctx, cancel := dbCtx()
	defer cancel()
	for i := 0; i < 16; i++ {
		rec := supportOfferRecord{
			code:    newSupportCode(),
			mode:    mode,
			data:    req.Payload.Data,
			expires: time.Now().UTC().Add(supportOfferTTL),
		}
		ok, err := s.db.putSupportOffer(ctx, rec)
		if err != nil {
			log.Printf("[hellokitty] support offer-save-data failed: %v", err)
			http.Error(w, "storage unavailable", http.StatusInternalServerError)
			return
		}
		if ok {
			log.Printf("[hellokitty] support offer-save-data mode=%s len=%d -> %s", mode, len(rec.data), tag(rec.code))
			writeJSON(w, http.StatusOK, offerSaveDataResponse{HumanReadableCode: rec.code})
			return
		}
	}
	http.Error(w, "could not allocate support code", http.StatusInternalServerError)
}

func (s *server) supportClaimSaveData(w http.ResponseWriter, r *http.Request, body []byte) {
	var req claimSaveDataRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
			return
		}
	}
	code := normCode(req.HumanReadableCode)
	if code == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "save data not found"})
		return
	}
	ctx, cancel := dbCtx()
	defer cancel()
	rec, found, err := s.db.consumeSupportOffer(ctx, code)
	if err != nil {
		log.Printf("[hellokitty] support claim-save-data failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	log.Printf("[hellokitty] support claim-save-data %s -> found=%t", tag(code), found)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "save data not found"})
		return
	}
	writeJSON(w, http.StatusOK, claimSaveDataResponse{
		Payload: &supportSavePayload{
			Mode: rec.mode,
			Data: rec.data,
		},
	})
}

// Sunblink.Game.SupportService.SaveDataItemGrant wire format (verified from v3.1.8 IL2CPP):
// GrantItems decodes payload.data via Convert.FromBase64String -> Encoding.UTF8.GetString ->
// Newtonsoft.Json.JsonConvert.DeserializeObject<SaveDataItemGrant>.
type saveDataItemGrant struct {
	Items []saveDataItemGrantEntry `json:"Items"`
}

type saveDataItemGrantEntry struct {
	ItemID   int `json:"ItemId"`
	Quantity int `json:"Quantity"`
}

type internalClaimCodeRequest struct {
	Items []struct {
		ItemID   int `json:"item_id"`
		Quantity int `json:"quantity"`
	} `json:"items"`
}

type internalClaimCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// internalClaimCode allocates a one-time S1 Support Code for an OpenPak Rewards
// cosmetic item grant. Mounted only on the private health/internal listener and
// gated by X-Internal-Key == HELLOKITTY_INTERNAL_KEY.
func (s *server) internalClaimCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.internalKey == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "internal claim codes disabled"})
		return
	}
	gotKey := r.Header.Get("X-Internal-Key")
	if len(gotKey) != len(s.internalKey) || subtle.ConstantTimeCompare([]byte(gotKey), []byte(s.internalKey)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad body"})
		return
	}
	var req internalClaimCodeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	if len(req.Items) == 0 || len(req.Items) > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "items must contain 1..20 entries"})
		return
	}
	grant := saveDataItemGrant{Items: make([]saveDataItemGrantEntry, 0, len(req.Items))}
	for _, it := range req.Items {
		if it.ItemID <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "item_id must be positive"})
			return
		}
		qty := it.Quantity
		if qty <= 0 {
			qty = 1
		}
		if qty > 99 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "quantity out of range"})
			return
		}
		grant.Items = append(grant.Items, saveDataItemGrantEntry{ItemID: it.ItemID, Quantity: qty})
	}
	rawGrant, err := json.Marshal(grant)
	if err != nil {
		http.Error(w, "marshal error", http.StatusInternalServerError)
		return
	}
	encoded := base64.StdEncoding.EncodeToString(rawGrant)
	ctx, cancel := dbCtx()
	defer cancel()
	for i := 0; i < 16; i++ {
		rec := supportOfferRecord{
			code:    newSupportCode(),
			mode:    "ItemGrant",
			data:    encoded,
			expires: time.Now().UTC().Add(supportOfferTTL),
		}
		ok, err := s.db.putSupportOffer(ctx, rec)
		if err != nil {
			log.Printf("[hellokitty] internal claim-code store failed: %v", err)
			http.Error(w, "storage unavailable", http.StatusInternalServerError)
			return
		}
		if ok {
			log.Printf("[hellokitty] internal rewards claim-code items=%d -> %s", len(grant.Items), tag(rec.code))
			writeJSON(w, http.StatusOK, internalClaimCodeResponse{
				Code:      rec.code,
				ExpiresAt: rec.expires,
			})
			return
		}
	}
	http.Error(w, "could not allocate support code", http.StatusInternalServerError)
}

func (s *server) analyticsEvents(w http.ResponseWriter, r *http.Request, body []byte) {
	var batch struct {
		Events []json.RawMessage `json:"events"`
	}
	_ = json.Unmarshal(body, &batch)
	writeJSON(w, http.StatusOK, map[string]any{
		"FailedRecordCount": 0,
		"Events":            []any{},
		"Total":             len(batch.Events),
	})
}
