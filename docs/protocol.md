# Sunblink REST API — the client's contract

Read from the Switch executable's managed metadata and IL2CPP code (Hello Kitty Island
Adventure `010027901C89C000`, base v0 US, Unity 2021.3.43f1 IL2CPP). Keep this file in
step with `cmd/hellokittyd`.

## Base URLs

Four first-party HTTPS deployments, each behind an API-Gateway stage prefix (`/live` or
`/prod`), each serving one OpenAPI-generated C# SDK:

| Base URL | SDK assembly | Purpose |
| --- | --- | --- |
| `https://shlax276jb.execute-api.us-east-1.amazonaws.com/prod` | `Sunblink.Invites` / `Sunblink.InviteCodeService` | 2-player invite-code rendezvous |
| `https://minsc.sunblink.io/prod` | `Sunblink.Savegamesservice` | Cloud saves (Switch uses local save storage; kept as a compat stub) |
| `https://gkbkwtb0ad.execute-api.us-east-1.amazonaws.com/prod` | `Sunblink.SupportService` | Support save transfer and device log upload |
| `https://61cg23vc38.execute-api.us-east-1.amazonaws.com/live` | `Sunblink.Analytics` | Telemetry event batches (`/applications/{applicationId}/events`) |

All four hosts are routed to `hellokittyd`, which strips one leading `/live` or `/prod`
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

## Other endpoints

| Request | Status | hellokittyd answers |
| --- | --- | --- |
| `savegames/upload`, `get`, `query`, `delete` | provisional (Switch uses local save mount) | stores/serves raw blobs in Postgres (`hk_saves`) |
| `support/claim-save-data`, `support/offer-save-data`, `support/send-device-logs` | stub | `200 {}`, logged |
| `servers/settings` | legacy probe path (not called by the game; kept for status probes) | built-in JSON or `-settings` file |
| anything else (e.g. analytics `/applications/.../events`) | stub | `200 {}`, logged |

Every query value is treated as identifying or authenticating and is never logged raw
(per-process HMAC tags only).

## Gameplay transports (served elsewhere)

- **Photon Realtime (primary on Switch):** `PhotonExternalTransportService` connects to
  `ns.photonengine.io` using `UseNameServer = true`, `Protocol = ConnectionProtocol.Udp`,
  `AuthMode = Auth`, and `AuthenticationValues` custom parameters `platform=switch`,
  `userId=<stableId>`, and `zz_token=<Switch NSA ID token>`. Served by
  `platforms/switch/games/photon`, whose `AccountIdentityRegistry.ExtractToken` accepts
  the JWT carried in `zz_token`.
- **Unity Gaming Services / Relay (alternate transport):** `player-auth`,
  `relay-allocations`, `qos-discovery` (and `social`) under `*.services.api.unity.com`,
  served by `platforms/switch/games/ugs`.
- **Content/news:** `lynx-live.s3.amazonaws.com/.../devinbox/v3` and `.../gamenews/v2`
  (mirrored at `d2gx77gza65ci6.cloudfront.net`). Static JSON, not intercepted.
- Not NEX/NPLN/Pia, not PlayFab, not EOS/Demonware.

## Open verification items

1. Redirect the Sunblink hostnames (`shlax276jb.execute-api.us-east-1.amazonaws.com` and
   the companion Sunblink hosts) in OpenPak's signed Switch ceiling and network profile so
   Harbor and Switch consoles route them to `hellokittyd`.
2. Confirm end-to-end 2-player invite allocate → resolve → Photon room join across two
   Harbor instances (including update v3.0.0) and verify whether `social.services.api.unity.com`
   is called during online play.

## Sources

Clean room: only the owner's own game client was examined (base v0 US dump, static IL2CPP
metadata and code analysis); no server code of the developer was seen or used.
