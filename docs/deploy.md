# Deploy: hello-kitty-island-adventure

## Running it

```
go run ./cmd/hellokittyd                                  # plain HTTP on :23600, health on :23601
HELLOKITTY_DATABASE_URL=postgres://... go run ./cmd/hellokittyd -settings ./settings.json
```

| Flag / env | Meaning |
| --- | --- |
| `-data` | unused (kept for old unit files); invite codes and saves live in Postgres |
| `HELLOKITTY_DATABASE_URL` | required: Postgres for invite codes (with their TTL) and cloud saves |
| `-settings` | a `servers/settings` JSON to serve instead of the built-in one |
| `-code-ttl` | invite-code lifetime (default `5m`) |
| `HKIA_PHOTON_APPID` / `HKIA_PHOTON_REGION` | Photon pointers in the built-in settings (default AppId `e13ef260-0318-4b36-8a4d-1dbc151f75f3`) |
| `CABINS_PUBLIC_BASE_URL` | optional public base URL for CabinsService upload/screenshot links (defaults to `https://<Host>/prod/cabins`) |
| `HELLOKITTY_INTERNAL_KEY` | optional shared key for `POST /internal/v1/rewards/claim-code` on `:23601` (issues one-time `S1` Support Codes for OpenPak Rewards cosmetics) |
| `PHOTON_URL` | Photon service base for the health report (default `http://127.0.0.1:8080`) |
| `UGS_URL` | UGS service base for the health report (default `http://127.0.0.1:22681`) |

Ports are in [ports.md](ports.md). Logs never carry a token, code, save id
or account: query values and bodies are tagged per process.

The five first-party hostnames (`shlax276jb...`, `minoc.sunblink.io`, `minsc.sunblink.io`,
`gkbkwtb0ad...`, `61cg23vc38...`) must resolve to this service with TLS terminated in front
(Traefik); the service only speaks plain HTTP.

## Container

The Dockerfile builds a static `hellokittyd` (`CGO_ENABLED=0`, `-trimpath`) into a
`gcr.io/distroless/static` image that runs as `nonroot:nonroot`, with `EXPOSE 23600 23601`
and `-data /data`.

## Capturing real sessions

Unknown routes log their body and answer `{}`, uploads are kept in Postgres, and `-settings`
serves a captured `servers/settings` verbatim, so a real session is easy to capture.

## Process termination

Send `SIGTERM` or `SIGINT` and allow at least ten seconds before forcing a stop.
Allow active requests up to six seconds to finish. Long-lived connections can close at the deadline.
Check the service logs before retrying interrupted writes.
