package main

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// memStore is the store for handler tests; production only uses Postgres (store.go).
type memStore struct {
	mu               sync.Mutex
	invites          map[string]inviteRecord
	saves            map[string][]byte
	nextScreenshotID int64
	screenshots      map[int64]cabinScreenshotRecord
	nextLayoutID     int64
	layouts          map[int64]cabinLayoutRecord
	reports          []struct{ code, reporter, reason string }
	supportOffers    map[string]supportOfferRecord
}

func newMemStore() *memStore {
	return &memStore{
		invites:       map[string]inviteRecord{},
		saves:         map[string][]byte{},
		screenshots:   map[int64]cabinScreenshotRecord{},
		layouts:       map[int64]cabinLayoutRecord{},
		supportOffers: map[string]supportOfferRecord{},
	}
}

func (m *memStore) putInvite(_ context.Context, rec inviteRecord) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.invites[rec.code]; ok && time.Now().Before(old.expires) {
		return false, nil
	}
	rec.payload = append([]byte(nil), rec.payload...)
	m.invites[rec.code] = rec
	return true, nil
}

func (m *memStore) getInvite(_ context.Context, code string) (inviteRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[code]
	if !ok || time.Now().After(inv.expires) {
		delete(m.invites, code)
		return inviteRecord{}, false, nil
	}
	inv.payload = append([]byte(nil), inv.payload...)
	return inv, true, nil
}

func (m *memStore) delInvite(_ context.Context, code, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if code != "" {
		delete(m.invites, code)
	}
	if id != "" {
		for k, v := range m.invites {
			if v.id == id {
				delete(m.invites, k)
			}
		}
	}
	return nil
}

func (m *memStore) putSave(_ context.Context, name, _ string, body []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves[name] = body
	return nil
}

func (m *memStore) names() []string {
	var out []string
	for n := range m.saves {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (m *memStore) latestSave(context.Context) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := m.names()
	if len(n) == 0 {
		return nil, false, nil
	}
	return m.saves[n[len(n)-1]], true, nil
}

func (m *memStore) saveNames(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.names(), nil
}

func (m *memStore) delSaves(_ context.Context, tag string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for name := range m.saves {
		if strings.Contains(name, tag) {
			delete(m.saves, name)
			n++
		}
	}
	return n, nil
}

func (m *memStore) prepareCabinScreenshot(_ context.Context, ownerPubKey, contentType, uploadToken string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextScreenshotID++
	id := m.nextScreenshotID
	m.screenshots[id] = cabinScreenshotRecord{
		id:          id,
		ownerPubKey: ownerPubKey,
		contentType: contentType,
		uploadToken: uploadToken,
		createdAt:   time.Now().UTC(),
	}
	return id, nil
}

func (m *memStore) storeCabinScreenshotData(_ context.Context, id int64, contentType string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.screenshots[id]
	if !ok {
		return nil
	}
	rec.contentType = contentType
	rec.data = append([]byte(nil), data...)
	rec.uploaded = true
	m.screenshots[id] = rec
	return nil
}

func (m *memStore) getCabinScreenshot(_ context.Context, id int64) (cabinScreenshotRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.screenshots[id]
	if !ok {
		return cabinScreenshotRecord{}, false, nil
	}
	rec.data = append([]byte(nil), rec.data...)
	return rec, true, nil
}

func (m *memStore) createCabinLayout(_ context.Context, rec cabinLayoutRecord) (cabinLayoutRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.layouts {
		if existing.shareCode == rec.shareCode {
			return cabinLayoutRecord{}, false, nil
		}
	}
	m.nextLayoutID++
	rec.id = m.nextLayoutID
	rec.createdAt = time.Now().UTC()
	m.layouts[rec.id] = rec
	return rec, true, nil
}

func (m *memStore) getCabinLayoutByCode(_ context.Context, code string) (cabinLayoutRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range m.layouts {
		if rec.shareCode == code {
			return rec, true, nil
		}
	}
	return cabinLayoutRecord{}, false, nil
}

func (m *memStore) listCabinLayoutsByIDs(_ context.Context, ids []int64) ([]cabinLayoutRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []cabinLayoutRecord
	for _, rec := range m.layouts {
		if want[rec.id] {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out, nil
}

func (m *memStore) recordCabinLayoutCopy(_ context.Context, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.layouts[id]
	if !ok {
		return false, nil
	}
	rec.copyCount++
	m.layouts[id] = rec
	return true, nil
}

func (m *memStore) updateOwnedCabinLayout(_ context.Context, id int64, ownerPubKey, title string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.layouts[id]
	if !ok || rec.ownerPubKey != ownerPubKey {
		return false, nil
	}
	rec.layoutTitle = title
	m.layouts[id] = rec
	return true, nil
}

func (m *memStore) deleteOwnedCabinLayout(_ context.Context, id int64, ownerPubKey string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.layouts[id]
	if !ok || rec.ownerPubKey != ownerPubKey {
		return false, nil
	}
	delete(m.layouts, id)
	return true, nil
}

func (m *memStore) recordCabinReport(_ context.Context, code, reporterPubKey, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports = append(m.reports, struct{ code, reporter, reason string }{code, reporterPubKey, reason})
	return nil
}

func (m *memStore) putSupportOffer(_ context.Context, rec supportOfferRecord) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.supportOffers[rec.code]; ok && time.Now().Before(old.expires) {
		return false, nil
	}
	m.supportOffers[rec.code] = rec
	return true, nil
}

func (m *memStore) consumeSupportOffer(_ context.Context, code string) (supportOfferRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.supportOffers[code]
	delete(m.supportOffers, code)
	if !ok || time.Now().After(rec.expires) {
		return supportOfferRecord{}, false, nil
	}
	return rec, true, nil
}
