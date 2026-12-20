# Hello Kitty Island Adventure

OpenPak's Hello Kitty Island Adventure Server.

| | |
| --- | --- |
| Game | [Hello Kitty Island Adventure](https://openpak.org/titles#t-72360) |
| Network | Nintendo Switch |
| Title ID | `010027901C89C000` |
| Licence | AGPL-3.0-only |

## What it serves

| Host | What | Served by |
| --- | --- | --- |
| `shlax276jb.execute-api.us-east-1.amazonaws.com` (`/prod`) | Invite-code rendezvous (`invitecode/*`) | this repo (`hellokittyd`) |
| `minoc.sunblink.io` (`/prod/cabins`) | Cabin layout sharing & screenshots (`Sunblink.Backend.CabinsService` v1, added in v3.x) | this repo (`hellokittyd`) |
| `minsc.sunblink.io` (`/prod`) | Cloud saves (`savegames/*`) | this repo (`hellokittyd`) |
| `gkbkwtb0ad.execute-api.us-east-1.amazonaws.com` (`/prod`) | Support save transfer & device logs (`support/*`) | this repo (`hellokittyd`) |
| `61cg23vc38.execute-api.us-east-1.amazonaws.com` (`/live`) | Analytics (`/applications/*/events`) | this repo (`hellokittyd`) |
| Photon Realtime (`ns.photonengine.io`, UDP, AppId `e13ef260-0318-4b36-8a4d-1dbc151f75f3`) | Multiplayer sessions (Netcode-over-Photon rooms) | [`photon`](https://github.com/openpak/photon) |
| Unity Gaming Services (`player-auth`, `relay-allocations`, `qos-discovery`, `social`) | Auth, Relay transport, QoS, social | [`ugs`](https://github.com/openpak/ugs) |

Not NEX, not PlayFab: the build carries neither (see [protocol](docs/protocol.md)).

## Run

```sh
go run ./cmd/hellokittyd
```

| Flag / env | Meaning |
| --- | --- |
| `-data` | unused (kept for old unit files); invite codes and saves live in Postgres |
| `HELLOKITTY_DATABASE_URL` | required: Postgres for invite codes (with their TTL) and cloud saves |
| `-settings` | a `servers/settings` JSON to serve instead of the built-in one |
| `-code-ttl` | how long an allocated invite code stays resolvable (default `5m`) |
| `HKIA_PHOTON_APPID` / `HKIA_PHOTON_REGION` | Photon pointers served in the built-in settings (default AppId `e13ef260-0318-4b36-8a4d-1dbc151f75f3`) |
| `CABINS_PUBLIC_BASE_URL` | optional override for the public base URL returned in CabinsService upload/screenshot URLs (defaults to `https://<Host>/prod/cabins`) |
| `HELLOKITTY_INTERNAL_KEY` | optional shared key for `POST /internal/v1/rewards/claim-code` on `:23601` (mints one-time `S1` Support Codes for OpenPak Rewards cosmetics) |
| `PHOTON_URL` | Photon service base for the health report (default `http://127.0.0.1:8080`) |
| `UGS_URL` | UGS service base for the health report (default `http://127.0.0.1:22681`) |

## Docs

- [Protocol](docs/protocol.md)
- [Deploy](docs/deploy.md)
- [Ports](docs/ports.md)

Live compatibility status: [openpak.org/titles#t-72360](https://openpak.org/titles#t-72360).

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).
