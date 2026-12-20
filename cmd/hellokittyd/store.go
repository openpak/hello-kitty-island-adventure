package main

// Durable state in Postgres (HELLOKITTY_DATABASE_URL, required): invite codes with their expiry and the
// cloud save blobs. Nothing is kept in memory or in files, so a restart loses neither. The pool is
// capped at three connections (openpak/prds#85).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const schema = `CREATE TABLE IF NOT EXISTS hk_invites (
	code              text PRIMARY KEY,
	host_tag          text NOT NULL,
	expires_at        timestamptz NOT NULL,
	invite_id         text NOT NULL DEFAULT '',
	app               text NOT NULL DEFAULT '',
	scope             text NOT NULL DEFAULT '',
	payload           bytea NOT NULL DEFAULT ''::bytea,
	type_name         text NOT NULL DEFAULT '',
	use_common_suffix boolean NOT NULL DEFAULT false
);
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS invite_id text NOT NULL DEFAULT '';
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS app text NOT NULL DEFAULT '';
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS scope text NOT NULL DEFAULT '';
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS payload bytea NOT NULL DEFAULT ''::bytea;
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS type_name text NOT NULL DEFAULT '';
ALTER TABLE hk_invites ADD COLUMN IF NOT EXISTS use_common_suffix boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS hk_invites_expires ON hk_invites (expires_at);
CREATE INDEX IF NOT EXISTS hk_invites_id ON hk_invites (invite_id) WHERE invite_id <> '';
CREATE TABLE IF NOT EXISTS hk_saves (
	name       text PRIMARY KEY,
	tag        text NOT NULL,
	body       bytea NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS hk_cabin_screenshots (
	id           bigserial PRIMARY KEY,
	owner_pubkey text NOT NULL DEFAULT '',
	content_type text NOT NULL DEFAULT 'image/jpeg',
	upload_token text NOT NULL DEFAULT '',
	data         bytea NOT NULL DEFAULT ''::bytea,
	uploaded     boolean NOT NULL DEFAULT false,
	created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS hk_cabin_layouts (
	id            bigserial PRIMARY KEY,
	share_code    text NOT NULL UNIQUE,
	owner_pubkey  text NOT NULL,
	layout_title  text NOT NULL DEFAULT '',
	app_version   text NOT NULL DEFAULT '',
	dlcs_json     text NOT NULL DEFAULT '[]',
	floorplan_id  integer NOT NULL DEFAULT 0,
	model         text NOT NULL DEFAULT '',
	platform      integer NOT NULL DEFAULT 0,
	screenshot_id bigint NOT NULL DEFAULT 0,
	thumbnail_id  bigint NOT NULL DEFAULT 0,
	tags_json     text NOT NULL DEFAULT '[]',
	visitors_json text NOT NULL DEFAULT '[]',
	copy_count    bigint NOT NULL DEFAULT 0,
	moderated     boolean NOT NULL DEFAULT false,
	created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS hk_cabin_layouts_owner ON hk_cabin_layouts (owner_pubkey);
CREATE TABLE IF NOT EXISTS hk_cabin_reports (
	id              bigserial PRIMARY KEY,
	share_code      text NOT NULL,
	reporter_pubkey text NOT NULL DEFAULT '',
	reason          text NOT NULL DEFAULT '',
	created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS hk_support_offers (
	code         text PRIMARY KEY,
	mode         text NOT NULL DEFAULT 'SaveState',
	payload_data text NOT NULL DEFAULT '',
	expires_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS hk_support_offers_expires ON hk_support_offers (expires_at)`

// inviteRecord is the persisted row for one allocated invite code.
type inviteRecord struct {
	code            string
	id              string
	hostTag         string
	app             string
	scope           string
	payload         []byte
	typeName        string
	useCommonSuffix bool
	expires         time.Time
}

// store is what the handlers keep their state in.
type store interface {
	// putInvite stores a fresh code; false means the code is taken (still live).
	putInvite(ctx context.Context, rec inviteRecord) (bool, error)
	// getInvite returns a live code's record; expired codes are dropped.
	getInvite(ctx context.Context, code string) (inviteRecord, bool, error)
	// delInvite deletes an invite by human-readable code and/or server-issued id.
	delInvite(ctx context.Context, code, id string) error
	putSave(ctx context.Context, name, tag string, body []byte) error
	// latestSave is the most recent blob by name; ok false when there is none.
	latestSave(ctx context.Context) ([]byte, bool, error)
	saveNames(ctx context.Context) ([]string, error)
	// delSaves removes the blobs whose name contains tag and returns how many.
	delSaves(ctx context.Context, tag string) (int, error)

	// CabinsService (minoc.sunblink.io/prod/cabins)
	prepareCabinScreenshot(ctx context.Context, ownerPubKey, contentType, uploadToken string) (int64, error)
	storeCabinScreenshotData(ctx context.Context, id int64, contentType string, data []byte) error
	getCabinScreenshot(ctx context.Context, id int64) (cabinScreenshotRecord, bool, error)
	createCabinLayout(ctx context.Context, rec cabinLayoutRecord) (cabinLayoutRecord, bool, error)
	getCabinLayoutByCode(ctx context.Context, code string) (cabinLayoutRecord, bool, error)
	listCabinLayoutsByIDs(ctx context.Context, ids []int64) ([]cabinLayoutRecord, error)
	recordCabinLayoutCopy(ctx context.Context, id int64) (bool, error)
	updateOwnedCabinLayout(ctx context.Context, id int64, ownerPubKey, title string) (bool, error)
	deleteOwnedCabinLayout(ctx context.Context, id int64, ownerPubKey string) (bool, error)
	recordCabinReport(ctx context.Context, code, reporterPubKey, reason string) error

	// SupportService (gkbkwtb0ad.execute-api.us-east-1.amazonaws.com/prod/support/*)
	putSupportOffer(ctx context.Context, rec supportOfferRecord) (bool, error)
	consumeSupportOffer(ctx context.Context, code string) (supportOfferRecord, bool, error)
}

type pgStore struct{ pool *pgxpool.Pool }

func openStore(ctx context.Context, url string) (*pgStore, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("HELLOKITTY_DATABASE_URL: invalid")
	}
	cfg.MaxConns = 3
	var pool *pgxpool.Pool
	for i := 0; ; i++ { // Postgres may come up after this unit
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				break
			}
			pool.Close()
		}
		if i >= 30 {
			return nil, fmt.Errorf("database unreachable: %w", err)
		}
		time.Sleep(2 * time.Second)
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	return &pgStore{pool}, nil
}

func (p *pgStore) putInvite(ctx context.Context, rec inviteRecord) (bool, error) {
	// An expired row under the same code is replaced; a live one makes the code taken.
	payload := rec.payload
	if payload == nil {
		payload = []byte{}
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO hk_invites (code, host_tag, expires_at, invite_id, app, scope, payload, type_name, use_common_suffix)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (code) DO UPDATE SET
			host_tag = EXCLUDED.host_tag,
			expires_at = EXCLUDED.expires_at,
			invite_id = EXCLUDED.invite_id,
			app = EXCLUDED.app,
			scope = EXCLUDED.scope,
			payload = EXCLUDED.payload,
			type_name = EXCLUDED.type_name,
			use_common_suffix = EXCLUDED.use_common_suffix
		WHERE hk_invites.expires_at <= now()`,
		rec.code, rec.hostTag, rec.expires, rec.id, rec.app, rec.scope, payload, rec.typeName, rec.useCommonSuffix)
	if err != nil {
		return false, err
	}
	// Opportunistic sweep of long-expired codes.
	_, _ = p.pool.Exec(ctx, `DELETE FROM hk_invites WHERE expires_at < now() - interval '1 hour'`)
	return tag.RowsAffected() == 1, nil
}

func (p *pgStore) getInvite(ctx context.Context, code string) (inviteRecord, bool, error) {
	var rec inviteRecord
	rec.code = code
	err := p.pool.QueryRow(ctx, `SELECT host_tag, expires_at, invite_id, app, scope, payload, type_name, use_common_suffix
		FROM hk_invites WHERE code = $1`, code).Scan(
		&rec.hostTag, &rec.expires, &rec.id, &rec.app, &rec.scope, &rec.payload, &rec.typeName, &rec.useCommonSuffix)
	if errors.Is(err, pgx.ErrNoRows) {
		return inviteRecord{}, false, nil
	}
	if err != nil {
		return inviteRecord{}, false, err
	}
	if time.Now().After(rec.expires) {
		_ = p.delInvite(ctx, code, "")
		return inviteRecord{}, false, nil
	}
	return rec, true, nil
}

func (p *pgStore) delInvite(ctx context.Context, code, id string) error {
	switch {
	case code != "" && id != "":
		_, err := p.pool.Exec(ctx, `DELETE FROM hk_invites WHERE code = $1 OR invite_id = $2`, code, id)
		return err
	case code != "":
		_, err := p.pool.Exec(ctx, `DELETE FROM hk_invites WHERE code = $1`, code)
		return err
	case id != "":
		_, err := p.pool.Exec(ctx, `DELETE FROM hk_invites WHERE invite_id = $1`, id)
		return err
	default:
		return nil
	}
}

func (p *pgStore) putSave(ctx context.Context, name, tag string, body []byte) error {
	_, err := p.pool.Exec(ctx, `INSERT INTO hk_saves (name, tag, body) VALUES ($1,$2,$3)
		ON CONFLICT (name) DO UPDATE SET body = EXCLUDED.body`, name, tag, body)
	return err
}

func (p *pgStore) latestSave(ctx context.Context) ([]byte, bool, error) {
	var body []byte
	err := p.pool.QueryRow(ctx, `SELECT body FROM hk_saves ORDER BY name DESC LIMIT 1`).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return body, err == nil, err
}

func (p *pgStore) saveNames(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT name FROM hk_saves ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (p *pgStore) delSaves(ctx context.Context, tag string) (int, error) {
	var t pgconn.CommandTag
	t, err := p.pool.Exec(ctx, `DELETE FROM hk_saves WHERE position($1 in name) > 0`, tag)
	return int(t.RowsAffected()), err
}

func marshalStringList(in []string) string {
	if in == nil {
		return "[]"
	}
	b, err := json.Marshal(in)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalStringList(raw string) []string {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func (p *pgStore) prepareCabinScreenshot(ctx context.Context, ownerPubKey, contentType, uploadToken string) (int64, error) {
	var id int64
	err := p.pool.QueryRow(ctx,
		`INSERT INTO hk_cabin_screenshots (owner_pubkey, content_type, upload_token) VALUES ($1, $2, $3) RETURNING id`,
		ownerPubKey, contentType, uploadToken).Scan(&id)
	return id, err
}

func (p *pgStore) storeCabinScreenshotData(ctx context.Context, id int64, contentType string, data []byte) error {
	_, err := p.pool.Exec(ctx,
		`UPDATE hk_cabin_screenshots SET content_type = $2, data = $3, uploaded = true WHERE id = $1`,
		id, contentType, data)
	return err
}

func (p *pgStore) getCabinScreenshot(ctx context.Context, id int64) (cabinScreenshotRecord, bool, error) {
	var rec cabinScreenshotRecord
	err := p.pool.QueryRow(ctx,
		`SELECT id, owner_pubkey, content_type, upload_token, data, uploaded, created_at FROM hk_cabin_screenshots WHERE id = $1`,
		id).Scan(&rec.id, &rec.ownerPubKey, &rec.contentType, &rec.uploadToken, &rec.data, &rec.uploaded, &rec.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return cabinScreenshotRecord{}, false, nil
	}
	return rec, err == nil, err
}

func (p *pgStore) createCabinLayout(ctx context.Context, rec cabinLayoutRecord) (cabinLayoutRecord, bool, error) {
	err := p.pool.QueryRow(ctx,
		`INSERT INTO hk_cabin_layouts (share_code, owner_pubkey, layout_title, app_version, dlcs_json, floorplan_id, model, platform, screenshot_id, thumbnail_id, tags_json, visitors_json)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		 ON CONFLICT (share_code) DO NOTHING
		 RETURNING id, created_at`,
		rec.shareCode, rec.ownerPubKey, rec.layoutTitle, rec.appVersion,
		marshalStringList(rec.dlcs), rec.floorplanID, rec.model, rec.platform,
		rec.screenshotID, rec.thumbnailID, marshalStringList(rec.tags), marshalStringList(rec.visitors),
	).Scan(&rec.id, &rec.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return cabinLayoutRecord{}, false, nil
	}
	if err != nil {
		return cabinLayoutRecord{}, false, err
	}
	return rec, true, nil
}

func scanCabinLayout(row pgx.Row) (cabinLayoutRecord, error) {
	var rec cabinLayoutRecord
	var dlcsRaw, tagsRaw, visitorsRaw string
	err := row.Scan(
		&rec.id, &rec.shareCode, &rec.ownerPubKey, &rec.layoutTitle, &rec.appVersion,
		&dlcsRaw, &rec.floorplanID, &rec.model, &rec.platform,
		&rec.screenshotID, &rec.thumbnailID, &tagsRaw, &visitorsRaw,
		&rec.copyCount, &rec.moderated, &rec.createdAt,
	)
	if err != nil {
		return cabinLayoutRecord{}, err
	}
	rec.dlcs = unmarshalStringList(dlcsRaw)
	rec.tags = unmarshalStringList(tagsRaw)
	rec.visitors = unmarshalStringList(visitorsRaw)
	return rec, nil
}

func (p *pgStore) getCabinLayoutByCode(ctx context.Context, code string) (cabinLayoutRecord, bool, error) {
	rec, err := scanCabinLayout(p.pool.QueryRow(ctx,
		`SELECT id, share_code, owner_pubkey, layout_title, app_version, dlcs_json, floorplan_id, model, platform, screenshot_id, thumbnail_id, tags_json, visitors_json, copy_count, moderated, created_at
		 FROM hk_cabin_layouts WHERE share_code = $1`, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return cabinLayoutRecord{}, false, nil
	}
	return rec, err == nil, err
}

func (p *pgStore) listCabinLayoutsByIDs(ctx context.Context, ids []int64) ([]cabinLayoutRecord, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, share_code, owner_pubkey, layout_title, app_version, dlcs_json, floorplan_id, model, platform, screenshot_id, thumbnail_id, tags_json, visitors_json, copy_count, moderated, created_at
		 FROM hk_cabin_layouts WHERE id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cabinLayoutRecord
	for rows.Next() {
		rec, err := scanCabinLayout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (p *pgStore) recordCabinLayoutCopy(ctx context.Context, id int64) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE hk_cabin_layouts SET copy_count = copy_count + 1 WHERE id = $1`, id)
	return tag.RowsAffected() == 1, err
}

func (p *pgStore) updateOwnedCabinLayout(ctx context.Context, id int64, ownerPubKey, title string) (bool, error) {
	tag, err := p.pool.Exec(ctx,
		`UPDATE hk_cabin_layouts SET layout_title = $3 WHERE id = $1 AND owner_pubkey = $2`,
		id, ownerPubKey, title)
	return tag.RowsAffected() == 1, err
}

func (p *pgStore) deleteOwnedCabinLayout(ctx context.Context, id int64, ownerPubKey string) (bool, error) {
	tag, err := p.pool.Exec(ctx,
		`DELETE FROM hk_cabin_layouts WHERE id = $1 AND owner_pubkey = $2`,
		id, ownerPubKey)
	return tag.RowsAffected() == 1, err
}

func (p *pgStore) recordCabinReport(ctx context.Context, code, reporterPubKey, reason string) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO hk_cabin_reports (share_code, reporter_pubkey, reason) VALUES ($1, $2, $3)`,
		code, reporterPubKey, reason)
	return err
}

func (p *pgStore) putSupportOffer(ctx context.Context, rec supportOfferRecord) (bool, error) {
	tag, err := p.pool.Exec(ctx,
		`INSERT INTO hk_support_offers (code, mode, payload_data, expires_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (code) DO UPDATE SET
		   mode = EXCLUDED.mode,
		   payload_data = EXCLUDED.payload_data,
		   expires_at = EXCLUDED.expires_at
		 WHERE hk_support_offers.expires_at <= now()`,
		rec.code, rec.mode, rec.data, rec.expires)
	if err != nil {
		return false, err
	}
	_, _ = p.pool.Exec(ctx, `DELETE FROM hk_support_offers WHERE expires_at < now() - interval '1 hour'`)
	return tag.RowsAffected() == 1, nil
}

func (p *pgStore) consumeSupportOffer(ctx context.Context, code string) (supportOfferRecord, bool, error) {
	var rec supportOfferRecord
	rec.code = code
	err := p.pool.QueryRow(ctx,
		`DELETE FROM hk_support_offers WHERE code = $1 RETURNING mode, payload_data, expires_at`, code).Scan(
		&rec.mode, &rec.data, &rec.expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return supportOfferRecord{}, false, nil
	}
	if err != nil {
		return supportOfferRecord{}, false, err
	}
	if time.Now().After(rec.expires) {
		return supportOfferRecord{}, false, nil
	}
	return rec, true, nil
}
