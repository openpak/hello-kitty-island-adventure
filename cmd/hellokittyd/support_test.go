package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSupportSendDeviceLogsAndSaveTransfer(t *testing.T) {
	s := testServer(t)

	// SendDeviceLogs must return a non-empty human_readable_log_id (IsRequired=True in SDK).
	w := serve(s, supHost, "/prod/support/send-device-logs", `{"logs":{"app":"hkia","app_version":"3.1.8"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("send-device-logs: %d %q", w.Code, w.Body.String())
	}
	var logResp sendDeviceLogsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &logResp); err != nil || !strings.HasPrefix(logResp.HumanReadableLogID, "LOG-") {
		t.Fatalf("bad log response: %q", w.Body.String())
	}

	// OfferSaveData returns an S1-prefixed human_readable_code (SupportService.CanBeLoadCode).
	offerBody := `{"payload":{"mode":"ItemGrant","data":"{\"Items\":[{\"ItemId\":42,\"Quantity\":1}]}"}}`
	w = serve(s, supHost, "/prod/support/offer-save-data", offerBody)
	if w.Code != http.StatusOK {
		t.Fatalf("offer-save-data: %d %q", w.Code, w.Body.String())
	}
	var offerResp offerSaveDataResponse
	if err := json.Unmarshal(w.Body.Bytes(), &offerResp); err != nil || !strings.HasPrefix(offerResp.HumanReadableCode, "S1") {
		t.Fatalf("bad offer code: %q", w.Body.String())
	}

	// ClaimSaveData returns the exact payload.
	claimBody, _ := json.Marshal(claimSaveDataRequest{HumanReadableCode: strings.ToLower(offerResp.HumanReadableCode)})
	w = serve(s, supHost, "/prod/support/claim-save-data", string(claimBody))
	if w.Code != http.StatusOK {
		t.Fatalf("claim-save-data: %d %q", w.Code, w.Body.String())
	}
	var claimResp claimSaveDataResponse
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil || claimResp.Payload == nil {
		t.Fatalf("bad claim response: %q", w.Body.String())
	}
	if claimResp.Payload.Mode != "ItemGrant" || !strings.Contains(claimResp.Payload.Data, `"ItemId":42`) {
		t.Fatalf("unexpected payload: %+v", claimResp.Payload)
	}

	// Unknown support code returns 404.
	w = serve(s, supHost, "/prod/support/claim-save-data", `{"human_readable_code":"S1NOPE99"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown support code: %d", w.Code)
	}
}

func TestAnalyticsEventsResponse(t *testing.T) {
	s := testServer(t)
	w := serve(s, "61cg23vc38.execute-api.us-east-1.amazonaws.com", "/live/applications/hkia/events", `{"events":[{"event_name":"boot"},{"event_name":"play"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("analytics: %d %q", w.Code, w.Body.String())
	}
	var resp struct {
		FailedRecordCount int   `json:"FailedRecordCount"`
		Events            []any `json:"Events"`
		Total             int   `json:"Total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Total != 2 || resp.FailedRecordCount != 0 {
		t.Fatalf("bad analytics response: %q", w.Body.String())
	}
}

func TestInternalRewardsClaimCode(t *testing.T) {
	s := testServer(t)

	// Disabled when HELLOKITTY_INTERNAL_KEY is empty.
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/rewards/claim-code", strings.NewReader(`{"items":[{"item_id":770131189,"quantity":1}]}`))
	rec := httptest.NewRecorder()
	s.internalClaimCode(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when disabled, got %d", rec.Code)
	}

	// Wrong key -> 401.
	s.internalKey = "test-secret-key"
	req = httptest.NewRequest(http.MethodPost, "/internal/v1/rewards/claim-code", strings.NewReader(`{"items":[{"item_id":770131189,"quantity":1}]}`))
	req.Header.Set("X-Internal-Key", "wrong-key")
	rec = httptest.NewRecorder()
	s.internalClaimCode(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong key, got %d", rec.Code)
	}

	// Valid key -> S1 code that claims once as Base64-encoded SaveDataItemGrant JSON.
	req = httptest.NewRequest(http.MethodPost, "/internal/v1/rewards/claim-code", strings.NewReader(`{"items":[{"item_id":770131189,"quantity":1}]}`))
	req.Header.Set("X-Internal-Key", "test-secret-key")
	rec = httptest.NewRecorder()
	s.internalClaimCode(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %q", rec.Code, rec.Body.String())
	}
	var issued internalClaimCodeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil || !strings.HasPrefix(issued.Code, "S1") || len(issued.Code) != 8 {
		t.Fatalf("bad issued code: %q", rec.Body.String())
	}

	// Claiming via Sunblink SupportService returns exact Base64-encoded SaveDataItemGrant.
	claimBody, _ := json.Marshal(claimSaveDataRequest{HumanReadableCode: issued.Code})
	w := serve(s, supHost, "/prod/support/claim-save-data", string(claimBody))
	if w.Code != http.StatusOK {
		t.Fatalf("claim-save-data: %d %q", w.Code, w.Body.String())
	}
	var claimResp claimSaveDataResponse
	if err := json.Unmarshal(w.Body.Bytes(), &claimResp); err != nil || claimResp.Payload == nil {
		t.Fatalf("bad claim response: %q", w.Body.String())
	}
	if claimResp.Payload.Mode != "ItemGrant" {
		t.Fatalf("mode = %q, want ItemGrant", claimResp.Payload.Mode)
	}
	decoded, err := base64.StdEncoding.DecodeString(claimResp.Payload.Data)
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	var grant saveDataItemGrant
	if err := json.Unmarshal(decoded, &grant); err != nil || len(grant.Items) != 1 || grant.Items[0].ItemID != 770131189 || grant.Items[0].Quantity != 1 {
		t.Fatalf("unexpected decoded grant: %s", string(decoded))
	}

	// One-time code: second claim returns 404.
	w = serve(s, supHost, "/prod/support/claim-save-data", string(claimBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second claim, got %d", w.Code)
	}
}
