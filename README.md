# plugin-registry

[![CI](https://github.com/blairham/plugin-registry/actions/workflows/ci.yml/badge.svg)](https://github.com/blairham/plugin-registry/actions/workflows/ci.yml)
[![CodeQL](https://github.com/blairham/plugin-registry/actions/workflows/codeql.yml/badge.svg)](https://github.com/blairham/plugin-registry/actions/workflows/codeql.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/blairham/plugin-registry/badge)](https://scorecard.dev/viewer/?uri=github.com/blairham/plugin-registry)
[![Go Reference](https://pkg.go.dev/badge/github.com/blairham/plugin-registry/host.svg)](https://pkg.go.dev/github.com/blairham/plugin-registry/host)
[![Go version](https://img.shields.io/github/go-mod/go-version/blairham/plugin-registry)](go.mod)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

A shared way to distribute and compose the pieces that chaos-lab, kind-compose and kind-aws are
built from:

- **providers**: versioned, signed plugin binaries that add a capability to a tool;
- **fragments**: versioned, parameterized configuration that the owner of a service publishes, so
  every project that needs it pulls one definition instead of keeping a copy. kind-compose renders
  them through a source plugin; the design is kind-compose's `docs/design-fragments.md`.

Both are OCI artifacts, pinned by digest in a lock file, and resolved offline once pinned.

Status: in use. This repository is the Go module chaos-lab and kind-compose host plugins with
(`host`, `hostcmd`), and the one every plugin publishes with (`publish`, `cmd/plugin-registry`):
addresses and versions (`address`, `version`), resolution and the lock (`resolve`, `lock`), the
digest-keyed cache (`cache`), signatures (`signature`, `trustroot`), sources and mirrors (`source`),
developer mode (`devconfig`) and the signed plugin index (`index`, built by `.github/workflows/index.yml`
from `catalog.yaml`). Published plugins include kind-compose's kind-aws provider, the kind-fragments
source plugin and its fragments, and chaos-lab's providers. The design, with what is still open, is
[docs/design.md](docs/design.md).

## Why

Before the registry, chaos-lab found a plugin by `PATH` lookup, each one installed by hand, one
Homebrew formula at a time, and the versions that worked together were written down only in
release notes. Two machines could run the same scenario against different provider versions with
nothing recording it, CI installed whatever was newest that day, and a plugin speaking an older
protocol failed mid-run at the gRPC handshake. The design's
[problem statement](docs/design.md#the-problem) has the detail. plugin-registry makes a plugin a
resolved dependency instead: required by constraint, pinned by digest in a lock, verified against a
Sigstore signature from a trusted identity, and cached once per machine for every host to share.

## What works

- **Addresses and versions**: `[<registry>/]<namespace>/<type>/<name>` addresses, `X.Y.Z` versions
  and constraints, and protocol families a host registers (`address`, `version`, `family`).
- **Resolution and the lock**: auto-resolve on first use, frozen mode in CI, `update` that refuses a
  version whose tag now names different content, and one lock covering every platform it lists
  (`resolve`, `lock`).
- **Verification**: every blob checked against its digest when fetched and again before it runs; a
  first resolve needs a Sigstore signature, keyless from a release workflow's identity, or a dev key
  for local layouts only (`signature`, `trustroot`).
- **Sources and mirrors**: anonymous reads from a registry (GHCR by default), a plain-HTTP local
  registry, or an OCI layout on disk; `<group> mirror` copies everything a lock pins to a layout so
  a project resolves with no network (`source`).
- **The shared cache**: one digest-keyed plugin directory under `$XDG_DATA_HOME/plugin-registry`,
  read by every host, with `cache prune` (`cache`).
- **Fragments**: published, pinned and resolved transitively like plugins, with the plugins each
  needs checked against the project (`artifact`, `resolve`, `host`).
- **The plugin index**: a signed, advisory index of every published version, with yanks,
  deprecations and search (`index`).
- **Developer mode**: `dev link` overrides a plugin with a local build or binary, `dev trust`
  trusts a local signing key (`devconfig`, `hostcmd`).
- **Launching**: go-plugin over gRPC, with the family's handshake and protocol negotiation
  (`launch`).
- **The CLI** release workflows and plugin authors run: `publish`, `publish fragment`,
  `index build`, `dev keygen` (`cmd/plugin-registry`).

## Quick start

The publisher's path, end to end, on one machine, with nothing pushed anywhere: make a dev signing
key, publish a plugin to an OCI layout on disk, build and sign the index, then resolve and verify it
the way a host does. Run it with scratch `XDG_*` directories so your real dev key and cache are
untouched.

```sh
go install github.com/blairham/plugin-registry/cmd/plugin-registry@latest
export XDG_CONFIG_HOME=$PWD/config XDG_DATA_HOME=$PWD/data
plugin-registry dev keygen
printf '#!/bin/sh\necho hello from the plugin\n' > hello-provider
plugin-registry publish -to=oci-layout://$PWD/registry \
  -address=acme/chaos-lab/provider/hello -version=v0.1.0 -protocol=1 \
  -binary=$(go env GOOS)/$(go env GOARCH)=hello-provider \
  -dev-key=$XDG_CONFIG_HOME/blairham/dev-key.pem
```

```text
Published oci-layout:///.../registry/acme/chaos-lab/provider/hello:0.1.0 sha256:331b77a11686e1d7f736a31158719b83d8339ba7d490cdd021b7b898c4f3be3f (1 platform(s)), signed.
```

The rest (the index, and a small Go host that verifies the signature, pins the plugin in a lock and
prints the verified binary, plus what an untrusted key looks like) is
[docs/getting-started.md](docs/getting-started.md).

## How it runs

There are two sides, and one module serves both.

- **A host** (chaos-lab, kind-compose) embeds `host` and mounts `hostcmd`'s commands (`init`,
  `update`, `<group> list/search/path/mirror`, `cache prune`, `dev link/unlink/list/trust`). When it
  needs a plugin, `Host.Plugin` uses a dev override if there is one, else the lock's pin, resolving
  and pinning first unless frozen. Resolving reads the advisory index, picks the newest version the
  constraint allows, checks the signature against the host's trust policies, fetches each
  platform's binary by digest into the shared cache, and writes the lock. `launch` then runs the
  binary over go-plugin.
- **A publisher** is a plugin's release workflow, running `plugin-registry publish` on its
  `published` event, so the keyless signature's certificate names that repository's
  `publish-plugin.yml` at the release tag. The index workflow here, `.github/workflows/index.yml`,
  rebuilds and signs `ghcr.io/blairham/registry-index` from `catalog.yaml` and the published
  versions. Locally, `-dev-key` and `-to=oci-layout://` stand in for both, which is the quick start.

The full model (addresses, the artifact, resolution, the lock, the plugin directory, mirrors, trust
and tag safety, the index, developer mode, fragments) is [docs/design.md](docs/design.md).

## Documentation

- [docs/README.md](docs/README.md): where everything is.
- [docs/getting-started.md](docs/getting-started.md): the publish-and-verify walkthrough, with its
  real output.
- [docs/reference/cli.md](docs/reference/cli.md): every `plugin-registry` command and flag, and
  the commands `hostcmd` gives a host.
- [docs/design.md](docs/design.md): the design, the measured facts it rests on, and its open
  questions.
- [SECURITY.md](SECURITY.md): what is verified, and how to verify a release.

### Known gaps

From the design's [open questions](docs/design.md#open-questions) and the code as it stands:

- **GHCR's anonymous pull limit is undocumented**, and nothing here measures it; mirrors are the
  answer if it is ever hit.
- **Whether GHCR keeps the OCI 1.1 `artifactType` field** is unverified. Nothing relies on it.
- **A first resolve trusts the release pipeline that signed it.** GHCR has no immutable tags; a
  locked project fetches by digest and `update` refuses a moved tag, but if a plugin's release
  pipeline is compromised the signature checks make it visible and cannot stop it. The design
  accepts this as [residual risk](docs/design.md#residual-risk).
- **There is no `verify` command.** Verification happens inside a host (`Host.Plugin`, `init`,
  `update`); a publisher checks a local publish by resolving it with a host, as the walkthrough
  does.
- **The CLI is released for linux and darwin only**, as archives, with no Homebrew formula; install
  it with `go install` or from the release archives.
- **`plugin-registry` with no command lists `dev` and `index` without a synopsis**, and
  `--version` prints `dev` for a `go install` build (the release stamps it).

## Tests

`go test -race ./...` runs every package's tests with no network and no registry login: registry
tests use an OCI layout on disk or an in-process registry, and every test points `XDG_DATA_HOME` and
`XDG_CONFIG_HOME` at a temp dir. `cmd/plugin-registry`'s `TestTheDeveloperFlow` is the quick start
as a test: keygen, publish to a layout, build and push the index, then a host that trusts the key
resolves through all of it. The one test that reads ghcr.io is opt-in:

```sh
PLUGIN_REGISTRY_IT_GHCR=1 go test -run TestGHCR ./source
```

CI runs the suite on Ubuntu and macOS, plus a fuzz job weekly and on `main`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Contributions need a signed [CLA](CLA.md), pull request
titles are Conventional Commits (release-please writes the changelog from them), and a change to
behavior changes [docs/design.md](docs/design.md) in the same pull request.

## Security

Verification is never optional: see [SECURITY.md](SECURITY.md) for what is checked, how to verify a
release's signed checksums, and how to report a vulnerability privately.

## License

Apache-2.0. See [LICENSE](LICENSE).
