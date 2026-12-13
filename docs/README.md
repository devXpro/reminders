# Reminders: developer notes

The user guide (what it does, install, what it stores) is the [main README](../README.md).

A Family Hub module: reminders that **ring**. Each person of a family keeps their reminders (once, or on a
repeat rule in their time zone), alone or shared with others of the family; when one comes due, the module asks the
hub to ring the iPhone and Apple Watch of each person it is for as a call (through the Family Hub AI app), rings
again every 2 minutes up to 5 times when nobody answers, snoozes a declined call for 10 minutes, and records who
heard it. It also sends a link (a Google Maps route, a video) to the family's phones as an ordinary notification
whose tap opens it (`link_send`). ChatGPT and Claude use it through the hub's MCP connector; every person also sees
their reminders in a Reminders tab of the hub's web app and iPhone app.

The module never talks to Apple or to a device: it writes the rings and links to its outbox, the hub reads them,
delivers them and reports what became of each (family-hub `docs/CONTRACT.md`, "Notifications" and "Tabs").

- [docs/API.md](API.md): the MCP tools, the hub's endpoints, the ring, the links, the tab, the schedule rules.
- [docs/SECURITY.md](SECURITY.md): identity, isolation, encryption, what is logged.
- [CHANGELOG.md](../CHANGELOG.md): what changed in each release.

## Layout

| Path | What |
|---|---|
| `hub-module.yaml`, `Dockerfile` | the module contract (family-hub `docs/CONTRACT.md`); `manifest.go` embeds the manifest |
| `cmd/reminders` | `reminders serve` (main process, port 8080) and `reminders worker` |
| `internal/server` | health, `/hub/v1/*` (status, setup, delete, the outbox and its results, the tab and its form), `/mcp` |
| `internal/core` | the logic: reminders, people, history, the worker's runs and rings, the outbox, links, the tab |
| `internal/schedule` | the RFC 5545 subset on a zone's local calendar |
| `internal/vault` | per-account data keys wrapped by the KEK |
| `internal/store` | Mongo and an in-memory store with one behaviour suite |
| `internal/worker` | the worker loop on one Mongo lease |

## Runtime

The hub's deployer sets `HUB_MODULE_ID`, `HUB_ISSUER`, `HUB_JWKS_FILE`, `HUB_KEK_FILE` and `HUB_DB_URL_FILE`. The
module has no secrets of its own and no setup: a hub with a push relay rings; a hub without one refuses the items,
and the history says "not delivered".

## Tests

```sh
make lint test        # golangci-lint; go test -race ./... (no Docker, no network)
make vuln             # govulncheck (network: the Go vulnerability database)
make integration      # Docker: the Mongo store suite in a throwaway mongo:8.0
make check FAMILY_HUB=<family-hub checkout at the pinned commit>   # Docker: the hub's full module check
```

`go test ./...` runs the hub's conformance suite in-process (`internal/server`), the DST tables of the schedule, the
escalation and the results on a fake clock, the tab in four languages and the person isolation. No test touches a
live service.

## Releases

A release is an annotated tag `vX.Y.Z` on `main` that equals `version:` in `hub-module.yaml` (tag `v2.0.0`, version
`2.0.0`). The Family Hub offers an update only to a release newer than the installed one; commits on `main` without a
tag are not offered.

1. Bump `version:` in `hub-module.yaml` (the binary reads its version from the embedded manifest), add the CHANGELOG
   entry, re-pin the base images' digests in the `Dockerfile` to their latest patch, and push the commit to `main`.
2. Tag it and push the tag: `git tag -a v2.0.0 -m v2.0.0 && git push origin v2.0.0`.
3. Publish the notes: `gh release create v2.0.0 --verify-tag --title v2.0.0 --notes "…"`.

Only the owner may create, move or delete `v*` tags (a tag ruleset), and a published tag is never moved.
