# Contributing

Thank you for considering a contribution. Please read the rules below before opening a pull request.

## 1. Verification is never optional

Every artifact is checked against its digest and, the first time it is resolved, against a signature
from a trusted identity. Never add a flag, option or fallback that skips either check, and never
trust a tag where a digest is available. A change to what is trusted, or how, changes
[`docs/design.md`](docs/design.md) in the same pull request. See [`SECURITY.md`](SECURITY.md).

## 2. The Contributor License Agreement

Contributions require a signed CLA; the text is in [`CLA.md`](CLA.md).

**Why.** The project may need to offer different licensing terms in future. That is only possible
if one party can license the whole work, and copyright in a contribution stays with its author
unless licensed onward.

The CLA does **not** take your copyright. You keep it; you grant a license broad enough to include
sublicensing, and you affirm the work is your own, including that no employer holds rights to it.

## Practical

- Open an issue before a large change, so the design can be agreed first. The design doc is the
  source of truth: a change to behavior changes it in the same pull request.
- Work on a branch and open a pull request against `main`. Pull requests are squash-merged, with
  the title as the commit subject.
- **The pull request title is a [Conventional Commit](https://www.conventionalcommits.org/en/v1.0.0/)**,
  and it is the changelog entry and the version bump: release-please reads the squash-merged
  subjects. The required **PR title** check fails one that is not.

  | Title | Bump | [`CHANGELOG.md`](CHANGELOG.md) |
  |---|---|---|
  | `feat!:` / `fix!:` (any type with `!`) | minor before 1.0, then major | ⚠ Breaking Changes |
  | `feat:` | minor | Added |
  | `fix:` (a compatible security fix too) | patch | Fixed |
  | `perf:` / `revert:` | patch | Performance / Reverted |
  | `docs:` `ci:` `build:` `refactor:` `test:` `chore:` `style:` | none | hidden |

  The text after the colon is the entry, so write it for someone upgrading.
- Commit messages explain the **why**, not a restatement of the diff.
- Commits must be signed.
- Every `.go` file carries the two-line SPDX header; the pre-commit hook fails without it.
- `pre-commit install` once per checkout. The hooks format, lint and scan for secrets on every
  commit; never bypass them with `--no-verify`.
- `go test -race ./...` must pass without network access or a registry login, and must never touch
  your real plugin cache or dev files: point `XDG_DATA_HOME` and `XDG_CONFIG_HOME` at `t.TempDir()`.
  Registry tests use an OCI layout on disk or an in-process registry; the one test that reads
  ghcr.io is opt-in (`PLUGIN_REGISTRY_IT_GHCR=1`).
  **New functionality comes with tests in the same pull request.** A bug fix comes with the test
  that would have caught it, and a new refusal with a test that it refuses beside one that the valid
  case still passes.
- Use neutral names in code, docs, examples, issues and pull requests: `example.dev`, `acme/*`.

## Releases

Releases are release-please's. Every merge to `main` updates one standing pull request,
`chore(main): release X.Y.Z`, with the next version and its `CHANGELOG.md` section. Merging it is
the release: it tags `vX.Y.Z`, and `release-please.yml` calls `release.yml`, which builds the CLI, signs and
attests the archives. Never tag by hand. `Release-As: X.Y.Z` in a PR body forces a version. A title that went wrong after the merge is fixed on the merged pull
request: add the messages it should have had between `BEGIN_COMMIT_OVERRIDE` and
`END_COMMIT_OVERRIDE` in its body, **separated by blank lines**. release-please starts at the first
`BEGIN_COMMIT_OVERRIDE` anywhere in the body, so never write that word elsewhere in a PR body.

Please also read the [Code of Conduct](CODE_OF_CONDUCT.md). Security issues go through
[SECURITY.md](SECURITY.md), never a public issue.
