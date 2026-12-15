# Changelog — hello-kitty-island-adventure

## v0.3.0 — 2026-12-15

- Implement the real OpenAPI-generated `Sunblink.Backend.InviteCodeService` wire contract extracted from the Switch build (`010027901C89C000`):
  - `POST /prod/invitecode/allocate` parses `InviteCodeRequest` (`expiration_time_seconds`, `data.{app,scope,data,data-type.{type-name,use-common-suffix}}`), persists the host's opaque invite payload and type metadata in Postgres (`hk_invites`), and responds with `InviteCodeResponse` (`server-time-utc` in ISO-8601 UTC `"o"` format, UUID `id`, and 6-char `human_readable_code`).
  - `GET /prod/invitecode/resolve` reads `human-readable-code`, `app`, and `scope` query params and returns `InviteData` (`server-time-utc`, `app`, `scope`, verbatim `data`, and `data-type`), or `404` on unknown/expired/mismatched entries.
  - `DELETE`/`POST /prod/invitecode/dispose` deletes by `human-readable-code` and/or `id`.
- Redact query strings (`tagQuery`) in request access logs so raw invite codes and IDs are never logged.
- Document verified host-to-service mapping and Photon Realtime UDP + Switch NSA ID token (`zz_token`) authentication in `README.md` and `docs/protocol.md`.

## v0.2.4 — 2026-12-14

- Handle termination during service restarts. Allow active requests up to six seconds to finish. Long-lived connections can close at the deadline.

## v0.2.2 — 2026-11-05

- docs: `docs/erasure.md` records why account erasure (openpak/prds#120) is not implemented: `hk_saves` and `hk_invites` are keyed by a per-process hash of an unvalidated Sunblink bearer, so nothing ties them to an OpenPak account. No code change.

## v0.2.1 — 2026-11-04

- Release workflow: tags publish ghcr.io/openpak/<repo> for amd64 and arm64 (same as the sibling game servers). No code change.

## v0.2.0 — 2026-11-04

- Invite codes (with their TTL) and cloud saves move to Postgres (`hk_invites`, `hk_saves`, `HELLOKITTY_DATABASE_URL`, pool of 3); the service refuses to start without it and nothing is kept in memory or in files. `-data` is now unused. Restart test against a real Postgres. (openpak/prds#85)

## v0.1.0 — 2026-11-04

- `hellokittyd`: the client's first-party Sunblink REST API on the three AWS
  API-Gateway deployments and `minsc.sunblink.io`. Invite-code rendezvous
  (allocate/resolve/dispose with TTL), file-backed cloud saves, provisional
  `servers/settings`, empty-JSON support and session-token stubs, unknown
  routes logged and answered empty for capture. Photon and UGS reachability
  in `/healthz`. Response shapes are provisional until a live capture lands.
