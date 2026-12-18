# AGENTS.md — plugin-registry

Working agreements for AI coding agents in this repo. The workspace-wide `AGENTS.md` one level up
applies too; this file wins on conflict.

## Project overview

A shared Go module that chaos-lab and kind-compose import to resolve, verify, pin and cache their
plugins, distributed as OCI artifacts on public GHCR. The design is in `docs/design.md`; Phase 1 is
being built.

## Quick reference

| Target | Does |
|---|---|
| `make build` | `go build ./...` |
| `make test` | `go test -race ./...` (CI runs it; locally, narrow with `-run` on the package you touched) |
| `make vet`, `make tidy`, `make fmt` | The usual |

## Structure

| Package | Holds |
|---|---|
| `address` | Plugin addresses: `[<registry>/]<namespace>/<host>/<kind>/<name>` |
| `version` | `X.Y.Z` versions, constraints, and choosing a version |
| `digest` | `sha256:<hex>` digests and streaming verification |
| `lock` | The lock file: format, validation, frozen mode, atomic locked writes |
| `cache` | The digest-keyed plugin cache |
| `source` | Where artifacts are read from: a registry (anonymous by default) or an OCI layout on disk |
| `artifact` | Publish, inspect and install plugin artifacts; every blob goes through the cache |
| `resolve` | Requirements to pins (auto-resolve, frozen, update, moved-tag refusal) and pins to binaries |
| `index` | The advisory index: catalog, build (refuses a re-pushed version), push, signed fetch; yanks, deprecations, search |
| `signature` | Sigstore bundles: attach by the `sha256-<hex>` tag schema, verify keyless (policy) or by key (dev mode) |
| `publish` | One release: push the index, refuse a different re-push, sign (keyless in CI, or a dev key), attach; resumable after a signing failure |
| `devconfig` | The user's dev file (`$XDG_CONFIG_HOME/<host>/dev.yaml`): overrides and trusted dev keys |
| `host` | What a host embeds: `Plugin(addr)` (dev override, else lock, pinning first unless frozen), `Ensure`, `Update`, `Mirror`, `Prune`, `LoadDev`, mirrors, trust, compatibility |
| `hostcmd` | The shared commands (hashicorp/cli): init, update, `<group> list/search/path/mirror`, cache prune, dev link/unlink/list/trust |
| `cmd/plugin-registry` | The CLI release workflows and plugin authors run: `publish`, `index build`, `dev keygen` |
| `trustroot` | The embedded Sigstore trusted root; refresh with `go generate ./trustroot` (network) |

`PLUGIN_REGISTRY_IT_GHCR=1 go test -run TestGHCRAnonymous ./source` reads a public package from
ghcr.io; it is skipped otherwise.

## Conventions

- The design doc is the source of truth until code lands. A change to behavior changes the doc in
  the same PR.
- Neutral names only in code, docs, examples, issues and PRs: example.dev, `acme/*`, the blairham
  tools. Never name an employer's repos, services or infrastructure.
- Plugins follow the hashicorp/go-plugin over gRPC pattern chaos-lab already uses.
