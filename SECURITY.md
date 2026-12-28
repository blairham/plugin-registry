# Security Policy

## What plugin-registry does

plugin-registry is a Go library that plugin hosts embed, and a CLI that release workflows and plugin
authors run. It decides which binaries a host will run, so its checks are the security boundary
between a host and the plugins it downloads. What it does:

- **It verifies every artifact.** An artifact is checked against its digest when it is fetched and
  again before it runs, and one resolved for the first time must carry a valid Sigstore signature
  from a trusted identity. No flag skips either check. The only way to run an unverified binary is a
  dev override, which names itself on every run and which frozen mode refuses.
- **It never trusts a tag.** A locked project fetches by digest; `update` refuses a version whose tag
  now resolves to a different digest, and a first resolve checks that the signing certificate names
  the expected repository and a tag of exactly that version.
- **It writes only its own directories.** The shared plugin cache under
  `$XDG_DATA_HOME/plugin-registry/plugins`, the dev files under `$XDG_CONFIG_HOME/plugin-registry/`,
  and the lock file a host names. A host's older per-host cache is read, never written.
- **It reads registries anonymously by default**, and stores no registry credentials.

The design, including what is accepted as residual risk, is in
[`docs/design.md`](docs/design.md#trust-and-tag-safety).

## Supported versions

plugin-registry is pre-stable (`v0.x`). Only the latest release receives fixes.

## Verifying a release

Releases are signed with [cosign](https://github.com/sigstore/cosign) keyless signing: the signature is tied to the
GitHub Actions workflow that built the release, not to a key someone could leak. `.github/workflows/release.yml`
runs the shared workflow in [blairham/.github](https://github.com/blairham/.github)
(`.github/workflows/go-release.yml`), so the signing identity is that shared workflow; the certificate also names this
repository. A release is built by a workflow running on `main` (release-please merges and tags, then calls it), so
the certificate names `main` as its ref and the release's commit as its SHA: pin the SHA, which ties the signature to
exactly that tag.

`checksums.txt` is signed; it lists the digest of every archive (the binaries and the source). Verify the
signature, then the archives against it. Releases up to `v0.6.0` were published without the signature; their
build provenance (`plugin-registry-<tag>.intoto.jsonl`, and `gh attestation verify`) is all they carry.

```sh
VERSION=v0.6.1   # the first signed release; any later tag works the same way
SHA=$(gh api "repos/blairham/plugin-registry/commits/$VERSION" --jq .sha)
cosign verify-blob \
  --certificate-identity-regexp '^https://github\.com/blairham/\.github/\.github/workflows/go-release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-repository blairham/plugin-registry \
  --certificate-github-workflow-sha "$SHA" \
  --bundle checksums.txt.sigstore.json checksums.txt
sha256sum --check --ignore-missing checksums.txt
```

Go modules are also pinned by the [Go checksum database](https://sum.golang.org): `go get` refuses a tag whose
content changed.

## Reporting a vulnerability

Report it privately through
[Security → Report a vulnerability](https://github.com/blairham/plugin-registry/security/advisories/new),
not in a public issue.

In scope, among others: a host running an artifact whose digest or signature does not verify, a moved
tag or a second digest for one version being accepted, a signature from an untrusted identity or the
wrong tag being accepted, and a write outside the directories above.
