# AGENTS.md — plugin-registry

Working agreements for AI coding agents in this repo. The workspace-wide `AGENTS.md` one level up
applies too; this file wins on conflict.

## Project overview

A shared Go module that chaos-lab and kind-compose import to resolve, verify, pin and cache their
plugins, distributed as OCI artifacts on public GHCR. The design is in `docs/design.md`; Phase 1 is
built (step 6, moving the chaos-lab providers onto a kind-aws target, is in progress elsewhere).

## Quick reference

| Target | Does |
|---|---|
| `make build` | `go build ./...` |
| `make test` | `go test -race ./...` (CI runs it; locally, narrow with `-run` on the package you touched) |
| `make vet`, `make tidy`, `make fmt` | The usual |

## Structure

| Package | Holds |
|---|---|
| `address` | Plugin addresses: `[<registry>/]<namespace>/<type>/<name>`, a type of two or more segments (`cluster/provider`); older `<host>/<kind>` types parse as before |
| `family` | Protocol families: what a host registers (name, address type, protocol versions, handshake cookie), and `*MismatchError` |
| `launch` | The shared plugin host: `Manager.Launch` (go-plugin over gRPC, the family's cookie, protocol negotiated from the family's versions, a `*family.MismatchError` on none in common), plugin stderr and go-plugin's log, `Exited`/`ExitStatus`, `Close`; `Serve` and `Launched` for the plugin's side |
| `version` | `X.Y.Z` versions, constraints, and choosing a version |
| `digest` | `sha256:<hex>` digests and streaming verification |
| `lock` | The lock file: format, validation, frozen mode, atomic locked writes; `fragments:` with each pin's `requiredBy` |
| `cache` | The plugin directory every host shares (`SharedDir`, `$XDG_DATA_HOME/plugin-registry/plugins`): blobs by digest, and each plugin linked at `<namespace>/<type, hyphenated>/<name>/<version>/<name>-<kind>`; a host's older `$XDG_DATA_HOME/<host>/plugins/registry` is read through (`Legacy`), never written |
| `source` | Where artifacts are read from: a registry (anonymous by default) or an OCI layout on disk |
| `artifact` | Publish, inspect and install plugin artifacts, and fragments (one manifest, a config and a tar of files); every blob goes through the cache |
| `resolve` | Requirements to pins (auto-resolve, frozen, update, moved-tag refusal) and pins to binaries; fragments resolved transitively, one version per address (`fragments.go`) |
| `index` | The advisory index: catalog, build (refuses a re-pushed version), push, signed fetch; yanks, deprecations, search |
| `signature` | Sigstore bundles: attach by the `sha256-<hex>` tag schema, verify keyless (policy) or by key (dev mode) |
| `publish` | One release: push the index, refuse a different re-push, sign (keyless in CI, or a dev key), attach; resumable after a signing failure |
| `devconfig` | The user's dev files, the shared one (`$XDG_CONFIG_HOME/plugin-registry/dev.yaml`, what `dev link` writes) and a host's own (`$XDG_CONFIG_HOME/<host>/dev.yaml`, `-host-only`, wins): overrides and trusted dev keys |
| `host` | What a host embeds: `Plugin(addr)` (dev override, else lock, pinning first unless frozen), `Ensure`, `Update`, `Mirror`, `Prune`, `LoadDev`, mirrors, trust, compatibility; `EnsureFragments`, `UpdateFragments`, `Fragment`, and the check that a project requires its fragments' plugins |
| `hostcmd` | The shared commands (hashicorp/cli): init, update, `<group> list/search/path/mirror`, cache prune, dev link/unlink/list/trust; init and update pin a host's fragments when `Options.Fragments` is set |
| `cmd/plugin-registry` | The CLI release workflows and plugin authors run: `publish`, `publish fragment` (deprecated: fragments moved to stack-fragments), `index build`, `dev keygen` |
| `trustroot` | The embedded Sigstore trusted root; refresh with `go generate ./trustroot` (network) |

`PLUGIN_REGISTRY_IT_GHCR=1 go test -run TestGHCR ./source` reads a public package from
ghcr.io; it is skipped otherwise.

## Conventions

- The design doc is the source of truth until code lands. A change to behavior changes the doc in
  the same PR.
- Neutral names only in code, docs, examples, issues and PRs: example.dev, `acme/*`, the blairham
  tools. Never name an employer's repos, services or infrastructure.
- Plugins follow the hashicorp/go-plugin over gRPC pattern chaos-lab already uses.

## Releases and the index

- Releases are release-please's: merge its "chore(main): release X.Y.Z" pull request. GoReleaser ships
  `plugin-registry` archives for linux and darwin; there is no Homebrew formula.
- `catalog.yaml` is the hand-kept half of the plugin index (descriptions, yanks, deprecations).
  `.github/workflows/index.yml` rebuilds and signs `ghcr.io/blairham/registry-index` on a schedule,
  on a catalog change, and when a plugin's `publish-plugin.yml` dispatches `plugin-released`. Hosts
  trust the index only when it is signed by that workflow on `main`.
- A plugin is published by `publish-plugin.yml` in its own repository, on the release's `published`
  event, so its signature carries `@refs/tags/v<version>`, or for one module of several
  `@refs/tags/[<dir>/]<name>/v<version>` (`signature.SignedFrom`). It cannot be a reusable workflow here:
  the certificate would then name this repository's workflow and ref instead.
- A fragment is published the same way, by `publish-plugin.yml` or `publish-fragment.yml`, at either
  its repository's `v<version>` tag or its own `<name>/v<version>` (`signature.TagRefs`; the
  default trust's `FragmentIdentity`). A plugin is accepted only from `publish-plugin.yml`, at
  `v<version>`, `<name>/v<version>` or a module tag `<dir>/<name>/v<version>`; both default
  identities end at `@refs/tags/`, and an old-form entry ending at `@refs/tags/v` that refuses a
  module tag says how to fix it.
