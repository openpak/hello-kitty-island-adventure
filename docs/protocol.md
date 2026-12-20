# Sunblink REST API — the client's contract

Read from the Switch executable's managed metadata and IL2CPP code (Hello Kitty Island
Adventure `010027901C89C000`, base v0 US and update v3.1.8 `v1638400`, Unity 2021.3.43f1
IL2CPP). Keep this file in step with `cmd/hellokittyd`.

## Base URLs

Five first-party HTTPS deployments, each behind an API-Gateway stage prefix (`/live` or
`/prod`), each serving one OpenAPI-generated C# SDK:

| Base URL | SDK assembly | Purpose |
| --- | --- | --- |
| `https://shlax276jb.execute-api.us-east-1.amazonaws.com/prod` | `Sunblink.Invites` / `Sunblink.InviteCodeService` | Invite-code rendezvous |
| `https://minoc.sunblink.io/prod/cabins` | `Sunblink.CabinsService` (added in v3.x / verified v3.1.8) | Cabin layout sharing, share codes, and screenshots |
| `https://minsc.sunblink.io/prod` | `Sunblink.Savegamesservice` | Cloud saves (Switch uses local save storage; kept as a compat stub) |
| `https://gkbkwtb0ad.execute-api.us-east-1.amazonaws.com/prod` | `Sunblink.SupportService` | Support save/item-grant transfer and device log upload |
| `https://61cg23vc38.execute-api.us-east-1.amazonaws.com/live` | `Sunblink.Analytics` | Telemetry event batches (`/applications/{applicationId}/events`) |

All five hosts are routed to `hellokittyd`, which strips one leading `/live` or `/prod`
segment before matching.

## InviteCodeService contract

Verified from the OpenAPI-generated `Sunblink.Backend.InviteCodeService` models and
`PublicApi` client in `Sunblink.Invites.dll`:

- **`POST /prod/invitecode/allocate`**
  - Request (`InviteCodeRequest`):
    ```json
    {
      "expiration_time_seconds": 300,
      "data": {
        "app": "...",
        "scope": "...",
        "data": "<opaque payload>",
        "data-type": {
          "type-name": "Sunblink.GameSession.PhotonGameSessionInviteCodeData",
          "use-common-suffix": true
        }
      }
    }
    ```
  - Response (`200 OK`, `InviteCodeResponse`):
    ```json
    {
      "server-time-utc": "2026-12-15T18:50:00.0000000Z",
      "id": "<uuid>",
      "human_readable_code": "ABCDEF"
    }
    ```
  - Note the mixed JSON key conventions (`expiration_time_seconds`, `human_readable_code`
    in snake_case; `server-time-utc`, `data-type`, `type-name`, `use-common-suffix` in
    kebab-case). `id` and `human_readable_code` (length `< 16`) are required by the client.
    `server-time-utc` uses ISO-8601 UTC (`"o"` format) and is checked against local clock.

- **`GET /prod/invitecode/resolve?human-readable-code=<code>&app=<app>&scope=<scope>`**
  - Response (`200 OK`, `InviteData`):
    ```json
    {
      "server-time-utc": "2026-12-15T18:50:00.0000000Z",
      "app": "...",
      "scope": "...",
      "data": "<exact payload from allocate>",
      "data-type": {
        "type-name": "...",
        "use-common-suffix": true
      }
    }
    ```
  - Returns `404` when unknown, expired, or when `app`/`scope` do not match the stored entry.
  - `data` and `data-type` are stored and returned verbatim so `InviteData.DecodeData()` can
    reconstruct `PhotonGameSessionInviteCodeData` or `RelayGameSessionInviteCodeData`.

- **`DELETE /prod/invitecode/dispose?id=<id>&human-readable-code=<code>&app=<app>&scope=<scope>`**
  - Deletes the invite by `human-readable-code` and/or `id`, returning `200 {}`.

## CabinsService contract (`https://minoc.sunblink.io/prod/cabins`, added in v3.x / v3.1.8)

Verified from `Sunblink.CabinsService.dll` and `Sunblink.Cabins.CabinsService` in update
v3.1.8 (`v1638400`). Every mutating/client call signs the raw JSON request body with a
save-local Ed25519 keypair (`CabinsIdentityModel`) and sets two headers:
`x-public-key` (base64 32-byte Ed25519 public key) and `x-signature` (base64 64-byte
Ed25519 signature over the raw request body). `hellokittyd` verifies signatures and
enforces `owner_pubkey` ownership on `updateOwned` and `deleteOwned`.

- **`GET /prod/cabins/v1/checkHealth`** -> `200 {"status":"ok"}`.
- **`POST /prod/cabins/v1/screenshots/prepare`**
  - Request: `{"content_type":"image/jpeg","content_length":12345}`
  - Response (`200`): `{"screenshot_upload":{"screenshot_id":1,"upload_url":"https://minoc.sunblink.io/prod/cabins/v1/screenshots/upload/1?token=..."}}`
- **`PUT /prod/cabins/v1/screenshots/upload/{id}?token=<tok>`**
  - Uploads raw `image/jpeg` bytes (max 4 MiB) into Postgres (`hk_cabin_screenshots`).
- **`GET /prod/cabins/v1/screenshots/{id}`**
  - Serves the uploaded screenshot or thumbnail image bytes.
- **`POST /prod/cabins/v1/layouts/create`** (Ed25519 signature required)
  - Request (`CreateLayoutV1Request`): `app_version`, `available_after`, `dlcs`, `floorplan_id`, `model`, `name`, `platform`, `screenshot_id`, `tags`, `thumbnail_id`, `visitors`.
  - Rejects future `available_after` with `422 {"code":"LAYOUT_UNPROCESSABLE_IN_FUTURE"}`.
  - Response (`200`, `CreateLayoutV1Response`): `{"layout": LayoutV1}` with server-assigned `id`, 8-char `share_code`, `screenshot_url`, and `thumbnail_url`.
- **`POST /prod/cabins/v1/layouts/getByCode`** (`{"code":"..."}`) -> `200 {"layout": LayoutV1}` or `404 {"code":"LAYOUT_NOT_FOUND" | "LAYOUT_MODERATED"}`.
- **`POST /prod/cabins/v1/layouts/listByIds`** (`{"ids":[...]}`) -> `200 {"layouts": [LayoutV1, ...]}`.
- **`POST /prod/cabins/v1/layouts/copy`** (`{"layout_id":1,"name":"..."}`) -> increments `copy_count`, returns `200 {}`.
- **`POST /prod/cabins/v1/layouts/updateOwned`** (`{"layout_id":1,"name":"..."}`, Ed25519 owner required) -> updates stored title, returns `200 {}`.
- **`POST /prod/cabins/v1/layouts/deleteOwned`** (`{"layout_id":1}`, Ed25519 owner required) -> deletes layout, returns `200 {}`.
- **`POST /prod/cabins/v1/layouts/reportByCode`** (`{"code":"...","reason":"..."}`) -> records report in `hk_cabin_reports`, returns `200 {}`.

## SupportService & Analytics contracts

| Request | Status | hellokittyd answers |
| --- | --- | --- |
| `POST /prod/support/send-device-logs` | implemented | `200 {"human_readable_log_id":"LOG-..."}` (required field in `SendDeviceLogsResponse`) |
| `POST /prod/support/offer-save-data` | implemented | stores `SaveDataPayload {mode, data}` (`SaveState` or `ItemGrant`) in `hk_support_offers` (24h TTL), returns `200 {"human_readable_code":"S1..."}` (`CanBeLoadCode` requires `S1` prefix) |
| `POST /prod/support/claim-save-data` | implemented | atomically consumes the code and returns `200 {"payload":{"mode":...,"data":...}}` or `404` |
| `POST /internal/v1/rewards/claim-code` (`:23601`, `X-Internal-Key`) | implemented | issues a one-time 24h `S1` Support Code whose `ItemGrant` payload is Base64-encoded UTF-8 JSON `{"Items":[{"ItemId":<int>,"Quantity":<int>}]}` (matching `SupportService.GrantItems` `FromBase64String` + `JsonConvert.DeserializeObject<SaveDataItemGrant>`) |
| `POST /live/applications/{applicationId}/events` | implemented | `200 {"FailedRecordCount":0,"Events":[],"Total":<count>}` (`GameEventSuccessResponse`) |
| `savegames/upload`, `get`, `query`, `delete` | provisional (Switch uses local save mount) | stores/serves raw blobs in Postgres (`hk_saves`) |
| `servers/settings` | legacy probe path (not called by the game; kept for status probes) | built-in JSON (including verified Switch Photon AppId `e13ef260-0318-4b36-8a4d-1dbc151f75f3`) or `-settings` file |
| anything else | stub | `200 {}`, logged |

Every query value is treated as identifying or authenticating and is never logged raw
(per-process HMAC tags only).

## Gameplay transports (served elsewhere)

- **Photon Realtime (primary on Switch):** `PhotonExternalTransportService` connects to
  `ns.photonengine.io` using `AppId = e13ef260-0318-4b36-8a4d-1dbc151f75f3` (hardcoded in
  `Sunblink.GameSession.PhotonMultiplayerPlatformTypes.AppId`), `UseNameServer = true`,
  `Protocol = ConnectionProtocol.Udp`, `AuthMode = Auth`, and `AuthenticationValues` custom
  parameters `platform=switch`, `userId=<stableId>`, and `zz_token=<Switch NSA ID token>`.
  Rooms set `PublishUserId = true`, `BroadcastPropsChangeToAll = true`, and
  `CustomRoomProperties["RoomOwner"] = <stableId>`; joining clients match `player.UserId`
  against `RoomOwner`, set `CustomProperties["JoinKey"]`, and exchange Unity Netcode packets
  as Photon custom-type events (`EventCode = 2`) addressed via `TargetActors`. Served by
  `platforms/switch/games/photon`.
- **Unity Gaming Services / Relay (alternate transport):** `player-auth`,
  `relay-allocations`, `qos-discovery` (and `social`) under `*.services.api.unity.com`,
  served by `platforms/switch/games/ugs`.
- **Content/news:** `lynx-live.s3.amazonaws.com/.../devinbox/v3` and `.../gamenews/v2`
  (mirrored at `d2gx77gza65ci6.cloudfront.net`). Static JSON, not intercepted.
- Not NEX/NPLN/Pia, not PlayFab, not EOS/Demonware.

## Open verification items

1. Route `minoc.sunblink.io` in prod Traefik (and TLS leaf SAN) to `hellokittyd:23600`
   (`.sunblink.io` is already in Switch signed redirect ceiling v22).
2. Add `e13ef260-0318-4b36-8a4d-1dbc151f75f3=010027901C89C000` to `OPENPAK_PHOTON_TITLES`
   and `e13ef260-0318-4b36-8a4d-1dbc151f75f3=hello-kitty-island-adventure` to
   `OPENPAK_PHOTON_REWARDS` in `openpak-photon` production config.
3. Confirm end-to-end 2-player invite allocate → resolve → Photon room join + Cabin layout
   share/import across two Harbor instances on update v3.1.8.

## Sources

Clean room: only the owner's own game client was examined (base v0 US and update v3.1.8
`v1638400` dumps, static IL2CPP metadata and code analysis); no server code of the
developer was seen or used.
