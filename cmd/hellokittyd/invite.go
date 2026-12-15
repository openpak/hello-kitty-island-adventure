package main

// The invite-code rendezvous (Sunblink.Backend.InviteCodeService, served on
// shlax276jb.execute-api.us-east-1.amazonaws.com/prod):
//
//   POST /invitecode/allocate
//     Body:  {"expiration_time_seconds":300,"data":{"app":"...","scope":"...","data":...,"data-type":{"type-name":"...","use-common-suffix":true}}}
//     Reply: {"server-time-utc":"...","id":"<uuid>","human_readable_code":"ABCDEF"}
//
//   GET  /invitecode/resolve?human-readable-code=ABCDEF&app=...&scope=...
//     Reply: {"server-time-utc":"...","app":"...","scope":"...","data":...,"data-type":{"type-name":"...","use-common-suffix":true}}
//
//   DELETE/POST /invitecode/dispose?id=<uuid>&human-readable-code=ABCDEF&app=...&scope=...
//     Reply: {}
//
// JSON property names (mixed snake_case and kebab-case) and query parameters
// come from the OpenAPI-generated Sunblink.Backend.InviteCodeService contract
// in the Switch build's managed metadata. See docs/protocol.md.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	iso8601UTCFormat = "2006-01-02T15:04:05.0000000Z"
	minInviteTTL     = 10 * time.Second
	maxInviteTTL     = time.Hour
)

type inviteDataType struct {
	TypeName        string `json:"type-name,omitempty"`
	UseCommonSuffix bool   `json:"use-common-suffix"`
}

type inviteData struct {
	ServerTimeUTC string          `json:"server-time-utc"`
	App           string          `json:"app"`
	Scope         string          `json:"scope"`
	Data          json.RawMessage `json:"data,omitempty"`
	DataType      *inviteDataType `json:"data-type,omitempty"`
}

type inviteCodeRequest struct {
	ExpirationTimeSeconds int         `json:"expiration_time_seconds"`
	Data                  *inviteData `json:"data"`
}

type inviteCodeResponse struct {
	ServerTimeUTC     string `json:"server-time-utc"`
	ID                string `json:"id"`
	HumanReadableCode string `json:"human_readable_code"`
}

// inviteStore hands out codes; the codes, payloads and expiry live in the store (Postgres).
type inviteStore struct {
	db  store
	ttl time.Duration
}

func newInviteStore(db store, ttl time.Duration) *inviteStore {
	return &inviteStore{db: db, ttl: ttl}
}

const codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

func newCode() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	for i, v := range b {
		b[i] = codeAlphabet[v%uint8(len(codeAlphabet))]
	}
	return string(b[:])
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func serverTimeUTC() string {
	return time.Now().UTC().Format(iso8601UTCFormat)
}

func normCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

func dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

func (st *inviteStore) allocate(rec inviteRecord, ttl time.Duration) (inviteRecord, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	if ttl <= 0 {
		ttl = st.ttl
	}
	rec.id = newUUID()
	for {
		rec.code = newCode()
		rec.expires = time.Now().UTC().Add(ttl)
		ok, err := st.db.putInvite(ctx, rec)
		if err != nil {
			return inviteRecord{}, err
		}
		if ok {
			return rec, nil
		}
	}
}

func (st *inviteStore) resolve(code string) (inviteRecord, bool, error) {
	ctx, cancel := dbCtx()
	defer cancel()
	return st.db.getInvite(ctx, normCode(code))
}

func (st *inviteStore) dispose(code, id string) error {
	ctx, cancel := dbCtx()
	defer cancel()
	return st.db.delInvite(ctx, normCode(code), strings.TrimSpace(id))
}

// inviteCode reads the human-readable code from the OpenAPI query parameter
// ("human-readable-code"), with fallbacks for alternate query or JSON spellings.
func inviteCode(r *http.Request, body []byte) string {
	keys := []string{"human-readable-code", "human_readable_code", "humanReadableCode", "code", "inviteCode", "invite_code", "joinCode"}
	for _, k := range keys {
		if v := r.URL.Query().Get(k); v != "" {
			return v
		}
	}
	var m map[string]any
	if len(body) > 0 && json.Unmarshal(body, &m) == nil {
		for _, k := range keys {
			if v, _ := m[k].(string); v != "" {
				return v
			}
		}
	}
	return ""
}

func inviteID(r *http.Request, body []byte) string {
	if v := r.URL.Query().Get("id"); v != "" {
		return v
	}
	var m map[string]any
	if len(body) > 0 && json.Unmarshal(body, &m) == nil {
		if v, _ := m["id"].(string); v != "" {
			return v
		}
	}
	return ""
}

func bearerTag(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		h = r.Header.Get("X-Authorization")
	}
	return tag(strings.TrimPrefix(strings.TrimSpace(h), "Bearer "))
}

func (s *server) inviteAllocate(w http.ResponseWriter, r *http.Request, body []byte) {
	var req inviteCodeRequest
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}

	ttl := s.invites.ttl
	if req.ExpirationTimeSeconds > 0 {
		ttl = time.Duration(req.ExpirationTimeSeconds) * time.Second
		if ttl < minInviteTTL {
			ttl = minInviteTTL
		} else if ttl > maxInviteTTL {
			ttl = maxInviteTTL
		}
	}

	rec := inviteRecord{hostTag: bearerTag(r)}
	if req.Data != nil {
		rec.app = req.Data.App
		rec.scope = req.Data.Scope
		if len(req.Data.Data) > 0 && string(req.Data.Data) != "null" {
			rec.payload = append([]byte(nil), req.Data.Data...)
		}
		if req.Data.DataType != nil {
			rec.typeName = req.Data.DataType.TypeName
			rec.useCommonSuffix = req.Data.DataType.UseCommonSuffix
		}
	}

	stored, err := s.invites.allocate(rec, ttl)
	if err != nil {
		log.Printf("[hellokitty] invite allocate failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	log.Printf("[hellokitty] invite allocate -> %s id=%s app=%s scope=%s payload=%dB ttl=%s",
		tag(stored.code), tag(stored.id), tag(stored.app), tag(stored.scope), len(stored.payload),
		time.Until(stored.expires).Round(time.Second))
	writeJSON(w, http.StatusOK, inviteCodeResponse{
		ServerTimeUTC:     serverTimeUTC(),
		ID:                stored.id,
		HumanReadableCode: stored.code,
	})
}

func (s *server) inviteResolve(w http.ResponseWriter, r *http.Request, body []byte) {
	code := inviteCode(r, body)
	if code == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invite code not found"})
		return
	}
	inv, ok, err := s.invites.resolve(code)
	if err != nil {
		log.Printf("[hellokitty] invite resolve failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	reqApp := q.Get("app")
	reqScope := q.Get("scope")
	if ok {
		if reqApp != "" && inv.app != "" && reqApp != inv.app {
			ok = false
		}
		if reqScope != "" && inv.scope != "" && reqScope != inv.scope {
			ok = false
		}
	}
	log.Printf("[hellokitty] invite resolve %s -> found=%t payload=%dB", tag(code), ok, len(inv.payload))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "invite code not found"})
		return
	}
	resp := inviteData{
		ServerTimeUTC: serverTimeUTC(),
		App:           inv.app,
		Scope:         inv.scope,
	}
	if len(inv.payload) > 0 && json.Valid(inv.payload) {
		resp.Data = json.RawMessage(inv.payload)
	}
	if inv.typeName != "" {
		resp.DataType = &inviteDataType{
			TypeName:        inv.typeName,
			UseCommonSuffix: inv.useCommonSuffix,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) inviteDispose(w http.ResponseWriter, r *http.Request, body []byte) {
	code := inviteCode(r, body)
	id := inviteID(r, body)
	if err := s.invites.dispose(code, id); err != nil {
		log.Printf("[hellokitty] invite dispose failed: %v", err)
		http.Error(w, "storage unavailable", http.StatusInternalServerError)
		return
	}
	log.Printf("[hellokitty] invite dispose code=%s id=%s", tag(code), tag(id))
	writeJSON(w, http.StatusOK, map[string]any{})
}
