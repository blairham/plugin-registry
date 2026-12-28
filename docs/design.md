# Design: a plugin registry for chaos-lab and kind-compose

**Status:** built, and released since v0.0.0 (v0.4.2 is current). Steps 1 to 5 of *Phase 1: the plan*
are done, and so are fragments (see *Fragments*). Step 6, moving kind-compose-provider and k3s-provider
onto a kind-aws target, is in progress in those repositories. The *Open questions* are still open,
except the kind-aws target contract, which kind-compose's `docs/design-target-providers.md` answers.
**Applies to:** chaos-lab and kind-compose (the hosts), and the plugins they run:
kind-compose-provider, k3s-provider, chaos-lab scenarios and extensions, and kind-aws.
**Code:** this repository, as one Go module that both hosts import.

## Summary

A user installs **chaos-lab, kind-compose and docker**. Everything else is downloaded, verified and
pinned by the tool that needs it, the way Terraform installs its providers:

```
brew:      chaos-lab                         kind-compose      (docker: a prerequisite)
             │ pulls (registry)                 │ pulls (registry)
           kind-compose-provider,             kind-aws
           k3s-provider, scenarios,
           extensions
             │ runs
           kind-compose (a prerequisite, version-checked)
```

- **Plugins are OCI artifacts on public GHCR.** They are free to host, pulled anonymously, addressed
  by digest and signed with cosign. There is no registry server and no website.
- **Each host keeps a lock file** that pins every plugin to a digest, for every platform. A pinned
  project resolves offline, and CI runs refuse to resolve anything the lock does not already pin.
- **A signed index**, itself an OCI artifact, adds search, yanking and deprecation. It is never needed
  to resolve or run anything.
- **Verification is mandatory.** No flag skips a digest or signature check.

Phase 1 is the registry. Fragments, shared parameterized configuration, are designed in kind-compose;
*Fragments* at the end records what this module owes them.

## The problem

### Plugins are found, not resolved

chaos-lab finds a plugin as a binary named `<name>-provider`, `<name>-scenario` or
`<name>-extension`, by `PATH` lookup (`internal/host/provider.go`). Each one is installed by hand,
one Homebrew formula at a time. The versions that work together are written down only in prose: a
provider's release notes say it "requires chaos-lab v0.1.0". So:

- Two machines can run the same scenario against different provider versions. Nothing records it,
  and nothing reports it.
- CI installs whatever the newest formula is on the day it runs.
- A plugin that speaks an older plugin protocol fails at the gRPC handshake, mid-run, with an error
  about a cookie rather than a version.

### Plugins call tools they do not manage

kind-compose-provider runs the `kind-compose` and `kind-aws` binaries (`internal/kc`,
`internal/kindaws`). k3s-provider runs both too, found on `PATH`. A user who installs only the
provider gets an error naming a missing binary, and the version of each binary is whatever was
installed last.

### kind-aws is all or nothing

kind-aws's stand-ins (RDS, ElastiCache, MSK, S3, ECR, Pod Identity, ALB/ACM) are built into one
binary that each provider drives separately, so two providers each carry their own kind-aws
integration.

## Goals

- A chaos-lab user installs chaos-lab, kind-compose and docker, and nothing else.
- Every plugin a project runs is pinned by content digest, on every platform the project supports.
- A pinned project resolves offline. A CI run resolves nothing that is not pinned.
- No upstream release reaches a project without a reviewable change to its lock file.
- Nothing new to operate: no server, no database, no paid service.

## Non-goals

- **Windows.** Supported platforms are `darwin/amd64`, `darwin/arm64`, `linux/amd64` and
  `linux/arm64`. Windows needs Unix-only process, signal and socket code in several repos replaced
  first, and is out of scope for now.
- **Installing docker or kind-compose.** Both are prerequisites. The hosts check their versions and
  say how to fix a mismatch; they never install them.
- **Automatic updates.** A new plugin version reaches a project through `update` and a committed lock
  change, never by floating.
- **In-process plugins.** Plugins stay hashicorp/go-plugin over gRPC, the pattern chaos-lab already
  uses. Go `plugin`, WASM and exec-and-parse-stdout are out.
- **A registry service.** See *Distribution*.

## Hosts and plugins

A **host** is a tool that resolves and runs plugins: chaos-lab and kind-compose. Each defines its
plugin kinds. A kind is a gRPC contract, a go-plugin handshake (protocol version and cookie) and a
dispense key.

| | chaos-lab | kind-compose |
|---|---|---|
| Installed by | brew | brew |
| Plugin kinds | `provider`, `scenario`, `extension` | `provider` (target) |
| First plugins | kind-compose-provider, k3s-provider, its scenarios | kind-aws |
| Declared in | `chaos-lab.yaml`, `requires.providers` | `kind-compose.yml`, `requires.providers` |
| Lock | `chaos-lab.lock` | `kind-compose.lock`, beside the environment's `kind-compose.yml` |
| Checks at `init` | kind-compose's version against each provider's range; docker reachable | docker reachable |

### chaos-lab

```yaml
# chaos-lab.yaml
requires:
  providers:
    chaos-lab/provider/kind-compose: "^0.7"
    chaos-lab/provider/k3s: "^0.2"
    chaos-lab/scenario/hard-kill: "1.0.3"
default-mode: local
modes:
  local:     {provider: kind-compose, options: {target: local}}
  container: {provider: k3s}
```

A mode still names a provider by its short name, so `modes:` is unchanged. The `requires:` entry
says which plugin that is, and at which version.

### kind-compose

kind-compose becomes a host, with the same go-plugin pattern as chaos-lab. Its `targets:` already
name where a project runs (`kind`, `context`, a vcluster). A provider is one more kind of target:

```yaml
# kind-compose.yml
requires:
  providers:
    kind-compose/provider/kind-aws: "^0.5"
targets:
  local:
    provider: kind-aws
    config: kind-aws.yml        # node groups, and the RDS, ElastiCache, MSK and S3 stand-ins
```

A target provider owns a cluster and what is installed into it beside the compose project. Its
contract is part of Phase 1 and is written separately. In outline:

| Call | Does |
|---|---|
| `Ensure` | Create or adopt the cluster, idempotently, and return its kube context |
| `Install` | Install the services the config declares into the project's namespace |
| `Describe` | Return endpoints, credentials and anything else a project's services or a scenario needs |
| `Uninstall` | Remove what `Install` made |
| `Delete` | Delete the cluster, when the target owns it |

### kind-aws: one binary, two roles

The kind-aws binary is a plugin when a host launches it (go-plugin's handshake cookie is in its
environment) and the normal CLI otherwise. One release publishes it to GHCR for kind-compose, and to
the Homebrew tap for anyone who runs it directly.

kind-aws commands that a user runs, such as `push`, `trust` and `s3 sync`, stay reachable without a
second install. `kind-compose plugin exec kind-aws -- s3 sync ./data s3://bucket` runs the version
the project's lock pins.

### Changes to the existing plugins

- **kind-compose-provider** stops running kind-aws. `internal/kindaws/` goes, and a project that
  wants AWS stand-ins names the kind-aws target in its `kind-compose.yml`. The provider only drives
  kind-compose.
- **k3s-provider** reaches kind-aws only through kind-compose, with a `context:` target pointing at
  its k3s cluster. It needs kind-compose **only when AWS services are requested**. A plain k3s run
  needs neither.
- **The provider formulas are deprecated** in the tap one release after the registry ships (see
  *Migration*).

## Addresses and versions

```
[<registry>/]<namespace>/<type>/<name>
```

- `<type>` is two or more segments and says what the plugin is, not which program runs it:
  `cluster/provider/k3s`, `stack/engine/k8s-rigging`, `cloud/aws/service/s3`. Any host that speaks
  the type's protocol family runs the plugin (see *Protocol families*).
- An older address names its host as the type's first segment, `<host>/<kind>`:
  `chaos-lab/provider/kind-compose`. It parses, locks and resolves exactly as it always has.
- `<registry>` is any OCI registry and defaults to `ghcr.io`; `<namespace>` defaults to the host's
  (`blairham`). So `chaos-lab/provider/kind-compose` is
  `ghcr.io/blairham/chaos-lab/provider/kind-compose`.
- Without a registry, four segments are ambiguous: `acme/cluster/provider/k3s` (a namespace and a
  two-segment type) or `cloud/aws/service/s3` (a three-segment type). The host's registered types
  settle it; a type no family registered reads as namespace-qualified, as before. A lock and the
  index always store the full address, which is never ambiguous. A publisher always names the
  namespace (`address.ParseQualified`).
- A version is spelled one way: `X.Y.Z`. There is no leading `v` (`1.2.0` and `v1.2.0` would be two
  tags for one version), no channel tag (`latest`, `dev`), and no `+build` (not a legal OCI tag
  character). Pre-releases (`1.2.0-rc.1`) are allowed and never chosen by a range unless the range
  names a pre-release.
- A constraint is an exact version, a semver range (`^1.2`, `~1.2.3`, `>=1.0 <2`), or `latest`, which
  means the highest release. Only `init` and `update` read constraints. Every other command reads
  the lock.
- **The digest is the pin, never the tag.**

### Protocol families

A **protocol family** is a contract a plugin serves and a host speaks: a cluster provider, a cluster
add-on, a stack engine, a fragment resolver, a cloud pack, chaos-lab's scenarios. The registry
knows none of them. A host registers the ones it speaks (`host.Host.Families`, package `family`):

| Field | Example |
|---|---|
| `Name` | `cluster-provider` |
| `Type` | `cluster/provider`: where its plugins are published |
| `Protocols` | `[1, 2]`: the versions this host speaks, oldest first |
| `Cookie` | the go-plugin handshake cookie, so no other family's plugin starts as this one |

A plugin declares the family and version it serves in its artifact config (`family`, `protocol`;
`plugin-registry publish -family`). A host refuses, with a `*family.MismatchError` that names both
sides:

- before resolving, an address whose type it registered no family for (and that is not one of its
  own older kinds);
- after installing, a plugin of another family, or of a version the host does not speak.

```
ghcr.io/acme/cluster/provider/k3s serves cluster-provider protocol 3; chaos-lab speaks cluster-provider protocol 1 or 2
```

A family registered for an older type (`chaos-lab/provider`) takes over its plugins, which declare
no family: its versions decide in place of `Host.Protocols`, which keeps accepting N and N−1 for a
host that registers none.

### Launching a plugin

Every host launches plugins the same way, with package `launch`; a host keeps only its contract
(the gRPC service and its go-plugin adapter) and its family registrations.

- `Manager.Launch` starts the binary with go-plugin over gRPC, with the family's cookie, and offers
  every version the family lists (go-plugin's versioned plugin sets). The plugin picks the newest it
  serves; none in common is a `*family.MismatchError`, the same error resolution gives.
- The plugin's stderr goes to the host's `Stderr`; go-plugin's own log, warnings and up by default,
  to the host's `Logger`.
- `Exited` closes, and `ExitStatus` says how, as soon as the process exits, even while a child it
  left behind still holds its output open (go-plugin reports the exit only once that output ends).
- `Close` stops every plugin the manager started, all at once; one launched after it is stopped at
  once. Clients are also go-plugin managed, so `goplugin.CleanupClients` reaches them.
- The plugin's side is `launch.Serve(family, protocol, dispense, adapter, nil)`.

## The artifact

A plugin version is an OCI **image index** with one manifest per supported platform.

- Each manifest's **config media type**, `application/vnd.blairham.plugin.config.v1+json`, is what
  marks it a plugin, so it is never mistaken for a container image. GHCR is measured to accept and
  serve custom config media types anonymously (Helm charts and Flux artifacts use the same mechanism).
  The OCI 1.1 `artifactType` field is set too, but nothing relies on it: GHCR keeping it is unverified.
- The config describes the binary:

  ```json
  {
    "host": "chaos-lab",
    "kind": "provider",
    "name": "kind-compose",
    "version": "0.7.0",
    "protocol": 1,
    "minHostVersion": "0.6.0",
    "requires": {"kind-compose": "^0.4"},
    "platform": {"os": "darwin", "architecture": "arm64"}
  }
  ```

  `requires` names prerequisites the host checks but never installs: here, the kind-compose version
  range the provider works with. A host-neutral plugin's `host` and `kind` split its type
  (`cluster`, `provider`), and it adds `"family": "cluster-provider"`, its `protocol` being its
  version of that family.
- The manifest's one layer is the binary as built, uncompressed, so the layer digest is the digest of
  the file that runs.
- Annotations carry the source repository, the commit and the release URL.
- The cosign signature and its sigstore bundle are attached to the index (see *Trust*), found by
  tag, not through the referrers API, which GHCR does not serve.

## Resolution

### Commands

Both hosts get the same commands from the shared module:

| Command | Does |
|---|---|
| `<host> init` | Resolve what the lock lacks, verify it, fetch it, write the lock. Check prerequisites |
| `<host> update [address…]` | Move pins within their constraints, and print what moved |
| `<host> providers list` | What the project requires and locks, and what is cached |
| `<host> providers search <text>` | Search the index |
| `<host> providers path <address>` | Where a locked plugin's binary is |
| `<host> providers mirror <dir>` | Write everything the lock pins to an OCI layout on disk |
| `<host> cache prune` | Remove cached plugins that no lock on this machine references |
| `kind-compose plugin exec <name> -- <args>` | Run a locked plugin's own CLI |

### Auto-resolve, and frozen mode

A host resolves on first use: a `run` or `up` that needs a plugin the lock lacks resolves it, verifies
it, and writes the lock, as `init` would. That is what makes "install chaos-lab and run a scenario"
work with no setup step.

**Frozen mode** turns that off. With `--locked`, or by default when the `CI` environment variable is
set, a missing or incomplete lock is an error that names the missing entries, not a write. This is
`cargo --locked` and `npm ci`: a CI run uses exactly what was reviewed, and a lock that nobody
commits can never decide what CI ran.

Every write to a lock takes an exclusive file lock beside it, so parallel runs never interleave
writes.

### Where a plugin comes from

At run time, in this order:

1. **A dev override** (see *Developer mode*). Every run that uses one says so, on stderr, by address
   and path.
2. **The lock:** the binary at the locked digest, from the host's plugin directory.
3. **`PATH`,** only for a plugin that is neither required nor locked. That is today's behavior, so
   no existing setup breaks when this lands. Once a project has a lock, a plugin found on `PATH`
   that the lock does not name is a warning.

### Choosing a version

The resolver picks the highest version that satisfies the constraint **and is available for every
platform the lock covers**. A version missing one of those platforms is never locked. If no version
qualifies, the error names the platform that is missing.

A lock covers the platform it was created on. `init --platform linux/amd64 --platform darwin/arm64`
adds others, and a project whose CI runs on Linux while its authors use Macs locks both.

### Prerequisites

`init`, and auto-resolve, check each prerequisite a plugin's config names:

- **kind-compose:** runs `kind-compose version` and compares it with the provider's range. A mismatch
  is an error with the fix: `needs kind-compose ^0.4, found 0.3.2: brew upgrade kind-compose`.
- **docker:** checks that the daemon answers.

A prerequisite is never installed by a host.

## The lock file

```yaml
# chaos-lab.lock — written by chaos-lab, committed
version: 1
platforms: [darwin/arm64, linux/amd64]
plugins:
  ghcr.io/blairham/chaos-lab/provider/kind-compose:
    version: 0.7.0
    constraint: "^0.7"
    digest: sha256:9a3e…                  # the image index
    platforms:
      darwin/arm64: sha256:1b7d…          # each platform's manifest
      linux/amd64:  sha256:c0e2…
    signer:
      issuer: https://token.actions.githubusercontent.com
      identity: https://github.com/blairham/kind-compose-provider/.github/workflows/publish-plugin.yml@refs/tags/v0.7.0
```

- One lock per host per project, in the same format. chaos-lab writes only `chaos-lab.lock`, and
  kind-compose only `kind-compose.lock`. Two hosts never write one file.
- Every platform's manifest digest is pinned, so a lock written on a Mac verifies on Linux CI without
  a second step.
- The signer is recorded. `update` reports a signer change as prominently as a version change,
  because a different publisher is a different thing even at the same version. A signer is its
  issuer and its workflow, the identity without its `@<ref>`, and the kind of tag it signed from:
  the ref itself is each version's own tag, so it changes with every version and is no change of
  signer, but a move from `v<version>` to `<name>/v<version>` (or to a branch) is.
- `update` prunes entries that nothing requires.

## The plugin directory

Every host on the machine shares one: `$XDG_DATA_HOME/plugin-registry/plugins/`, by default
`~/.local/share/plugin-registry/plugins/`, on macOS too. A host-neutral plugin serves every host
that speaks its family, so a plugin downloaded once serves them all; each host still pins it in its
own lock. It is data, not a cache: macOS and cleanup tools empty `~/Library/Caches` and
`~/.cache` freely, and `down` must run the exact plugin that set an environment up (see *Teardown
uses the version that set up*).

Before the shared directory each host kept its own, `$XDG_DATA_HOME/<host>/plugins/registry/`. A host
still reads its old directory: a blob the shared one lacks is verified there and copied in, so
nothing is downloaded again and a binary an environment was set up with is still found. The old
directory is never written or pruned; remove it once nothing set up before the move is still
standing.

```
plugins/
  blobs/sha256/<hex>                                    content, by digest
  blairham/cluster-provider/k3s/0.1.0/k3s-provider      what runs: a hard link to its blob
  blairham/chaos-lab-provider/k3s/0.1.0/k3s-provider    an older type, whole, so it never collides
  dev-builds/<source hash>/<name>-<kind>                dev overrides built from a Go module
  plugin-locks.txt                                      every lock on the machine, whichever host wrote it
  in-use/<host>                                         what each host's own records still run
```

- A plugin runs from its readable path, so a process list, an error or `providers path` names it
  rather than its digest. The link is a hard link to the blob (a copy where the file system refuses
  one), and is replaced if its content is not the blob's.
- An entry is written to a temporary name, checked against its digest, and renamed into place, so a
  half-written entry is never visible.
- The digest is checked again before a binary is executed.
- Entries are read-only (mode `0555`, directory `0700`).
- `cache prune` removes blobs and links that no lock on the machine references. A host records each
  lock it writes in `plugin-locks.txt`, so prune knows which locks exist.
  It also keeps what the host's own records still run (`Host.InUse`), and refuses to prune when those
  cannot be listed. A host writes that list to `in-use/<host>` each time it prunes and whenever it
  calls `Host.RecordInUse` (after setting up something it will tear down), and a prune by any host
  keeps what every `in-use/` file names.

## Mirrors

For air-gapped or rate-limited environments:

- `providers mirror <dir>` writes every artifact the lock pins, with its signatures, to an OCI image
  layout on disk.
- A `mirrors:` entry in the host's user config points resolution at that directory or at another OCI
  registry:

  ```yaml
  mirrors:
    ghcr.io/blairham: oci-layout:///srv/plugin-mirror     # or registry.internal.example/blairham
  ```

- A mirror is verified against the same lock digests and the same signatures, so a mirror can make
  resolution work offline but can never change what runs.

## Trust and tag safety

### Verification is mandatory

Every artifact is checked against its digest when fetched, and again before it runs. Every artifact
resolved for the first time must carry a valid signature from a trusted identity. **No flag skips
either check.** The only way to run an unverified binary is a dev override, which names itself on
every run.

### Who is trusted

```yaml
# host user config, or the project's chaos-lab.yaml / kind-compose.yml
trust:
  - namespace: blairham
    issuer: https://token.actions.githubusercontent.com
    identity: ^https://github\.com/blairham/[^/]+/\.github/workflows/publish-plugin\.yml@refs/tags/
    # optional: matched instead of identity for a fragment
    fragmentIdentity: ^https://github\.com/blairham/[^/]+/\.github/workflows/publish-(plugin|fragment)\.yml@refs/tags/
```

The default trust is the host's own namespace, with both identities as above: a plugin must come
from `publish-plugin.yml`, and a fragment from that or `publish-fragment.yml`, so a repository that
ships only fragments need not name its workflow after plugins. An entry without `fragmentIdentity`
holds fragments to `identity`. A plugin from any other namespace must be trusted
explicitly; resolving one that is not is an error, not a prompt.

Both identities end at `@refs/tags/`: which tag a version must be signed from is the code's check
(below), not the identity's. An entry written before plugins could be signed at a module tag ends
its `identity` at `@refs/tags/v`, and so refuses a plugin signed at, say,
`refs/tags/plugins/k3s/v0.1.0`; that refusal names the entry and says to end its identity at
`@refs/tags/`.

### Signatures

Each release workflow signs the plugin's image index with cosign keyless signing, from its GitHub
Actions OIDC identity. The signature's sigstore **bundle** (certificate, signature and transparency
log proof) is attached to the artifact.

GHCR does not implement the OCI 1.1 referrers API (measured: `GET /v2/<name>/referrers/<digest>` is
404 `MANIFEST_UNKNOWN` for a subject that exists), so attachments are found by the OCI 1.1 **tag
schema** fallback: a tag named `sha256-<hex>` for the subject's digest. That is the convention cosign
already uses on GHCR (measured: its `sha256-<hex>.sig` tags resolve anonymously). The client reads
attachments only through that tag schema, and checks every attachment against the subject digest
it names, so a re-pointed attachment tag can at worst hide a signature, which fails closed. The host ships the sigstore trust root inside its binary.
Together, those make verification **offline**: checking a signature needs no network call beyond
fetching the artifact.

The trust root changes rarely. Each host release ships the current one, and
`<host> trust-root update --from <file>` loads one by hand, for a machine that cannot reach the
network.

### Tags can move, so they are not trusted

GHCR does not prevent a tag from being re-pointed (measured 2026-12-18: there is no immutable-tag
setting for any account type, and the REST API has no endpoint for one; the feature request is open
as community discussion #181783). So nothing here relies on tags staying put.

1. **A locked project never reads a tag.** It fetches by digest, so a re-pointed tag has no effect.
2. **`update` refuses a moved tag.** If a version already in the lock now resolves to a different
   digest, `update` stops and prints both digests instead of taking the new one.
3. **A first resolve checks provenance.** The signing certificate must name the expected repository
   and a ref of exactly `refs/tags/v<version>` or `refs/tags/<name>/v<version>` (Go's convention
   for a module in a subdirectory), so one repository can publish several fragments or plugins,
   each with its own versions. A plugin may also be signed at a deeper module tag,
   `refs/tags/<dir>/<name>/v<version>` (`plugins/k3s/v0.1.0`), whose last directory is its name; a
   fragment may not (`signature.SignedFrom`). The version and the name are in the ref either way. A
   digest signed by another workflow, from a branch, for a different version, or at another plugin's
   or fragment's tag is refused.
4. **Two digests for one version are caught.** `update` checks the transparency log and the index for
   a second digest signed for the same version, and refuses the version if it finds one.

### Upstream

- Each plugin repository has a ruleset that forbids updating or deleting `v*` tags, so a release
  workflow cannot run twice for one version.
- The publish step refuses to push a tag that already exists.
- Release workflows run only on tags, write packages with the workflow token, and use no personal
  access tokens.
- The account that owns the namespace uses two-factor authentication. It is the root of trust for
  everything above.

### Residual risk

A project resolving a plugin for the first time trusts the release pipeline that signed it. If that
pipeline is compromised, checks 3 and 4 make the result visible, but no client-side check can stop
it. That is accepted.

## The index

`ghcr.io/blairham/registry-index` is a signed OCI artifact holding one JSON document:

```json
{
  "generated": "2027-01-04T10:00:00Z",
  "plugins": {
    "chaos-lab/provider/kind-compose": {
      "description": "Run chaos-lab scenarios against a kind-compose project",
      "source": "https://github.com/blairham/kind-compose-provider",
      "versions": {
        "0.7.0": {"digest": "sha256:9a3e…", "platforms": ["darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"]},
        "0.6.1": {"digest": "sha256:77b0…", "platforms": ["…"], "yanked": "tears down the wrong namespace on a shared cluster"},
        "0.6.0": {"digest": "sha256:0c41…", "platforms": ["…"], "deprecated": "use 0.7"}
      }
    }
  }
}
```

- **It is never needed to resolve or run anything.** `init` and `update` read it when they can reach
  it. When they cannot, resolution works exactly as it does without the index.
- **Yanked** versions are refused by `init` and `update`, with the reason. A project that already
  locks a yanked version keeps running, and every command that reads that lock warns.
- **Deprecated** versions resolve, with the message.
- **Search:** `providers search` and `providers list` read it. GHCR does not let anonymous clients
  list repositories, so the index is the only way to discover plugins.
- **Digests** in the index are a second, independent check against a moved tag.
- **It is built by a workflow in this repository.** The workflow reads GHCR's tag listings for every
  known plugin, merges in the yank and deprecation entries kept in this repository, signs the result
  and pushes it. It runs when a plugin releases, triggered with the GitHub App the release workflows
  already use, never a personal token. It also runs on a schedule as a backstop, so a release the
  trigger missed still appears. A version not yet in the index resolves normally.

## Developer mode

Working on a plugin, or on a host, must never mean publishing an image to try a change. Developer
mode replaces a plugin with a local build, everywhere it would run, without touching a lock file.

### Overrides

```sh
chaos-lab dev link chaos-lab/provider/kind-compose ~/src/kind-compose-provider   # a Go module dir
chaos-lab dev link chaos-lab/scenario/hard-kill ./bin/hard-kill-scenario          # or a binary
kind-compose dev link kind-compose/provider/kind-aws ~/src/kind-aws
chaos-lab dev list
chaos-lab dev unlink chaos-lab/provider/kind-compose
```

- An override maps an address to a **binary** or to a **Go module directory**. For a directory, the
  host runs `go build` before launching the plugin, but only when the sources changed: it hashes the
  module's `.go` files, `go.mod` and `go.sum`, and keeps builds in a dev cache keyed by that hash. So
  editing a file and re-running the scenario picks the change up, and running again without an edit
  costs nothing.
- Overrides live in the **user's** dev files, never in a project file, so they cannot be committed
  by accident. `dev link` writes the one every host reads, `$XDG_CONFIG_HOME/plugin-registry/dev.yaml`,
  so one link points every CLI at the build; `dev link -host-only` writes the host's own
  (`$XDG_CONFIG_HOME/chaos-lab/dev.yaml`), which wins over the shared one override by override.
  `dev unlink` removes an override from both, `dev list` shows both. The shared module owns these
  files, so `dev link` can rewrite them without knowing the host's own config format.
  `<HOST>_DEV_OVERRIDES` and `PLUGIN_REGISTRY_DEV_OVERRIDES` (a path to such a file) set them for
  one shell.
- **Overrides reach nested hosts.** chaos-lab runs kind-compose-provider, which runs kind-compose,
  which runs kind-aws. kind-compose reads its own user config, so a kind-aws override applies inside
  a chaos-lab run with no flag passed down the chain. A host also passes its override file to the
  plugins it launches, through `<HOST>_DEV_OVERRIDES`, so an override set for one shell reaches them
  too.
- **The kind-compose prerequisite** can be a development build the same way: `KIND_COMPOSE_BIN`, or
  `dev link kind-compose <path>`, which the version check then skips, naming the build it is using.
- An override can name an address that no lock or registry has yet, for a plugin that has never been
  published.

### What an override does not change

- **The lock is never written** from an override. The project's lock still names the published
  version, so unlinking returns to exactly what is pinned.
- **Every run says it is using one,** on stderr, with the address, the path and the build's digest.
  The run record lists overridden plugins with that digest and `"dev": true`, so a result produced
  on a development build can never be mistaken for one produced on a release.
- **Frozen mode refuses overrides.** A CI run with an override set fails, naming it. CI tests what is
  pinned; a plugin's own CI tests its sources directly.
- Verification of everything that is **not** overridden is unchanged.

### Testing the publish path without publishing

To exercise packaging, signing and resolution end to end:

```sh
plugin-registry dev keygen
chaos-lab dev trust blairham ~/.config/blairham/dev-key.pub.pem
plugin-registry publish -to oci-layout://$HOME/.local/share/blairham/dev-registry -dev-key ...
chaos-lab init   # with a mirror: ghcr.io/blairham=oci-layout://$HOME/.local/share/blairham/dev-registry
```

- `publish -to oci-layout://` writes the artifact exactly as a release would, to a directory instead
  of GHCR.
- `-dev-key` signs with the local key that `plugin-registry dev keygen` creates. A host trusts that
  key only when the user's dev file lists it (`<host> dev trust`), and only for artifacts read from
  a local layout. It is never trusted for anything fetched from a registry.
- Pointing a host's mirror at the directory resolves through the full path: index, digests,
  signature, platforms, lock. Nothing is pushed.

### Working across repositories

A change that spans a host and a plugin, such as a new field in chaos-lab's provider contract, uses a
`go.work` file listing both checkouts, so the plugin builds against the local host module. The `dev
link` build runs inside the module directory and honors a `go.work` it finds there.

## Reproducibility and lifecycle

### What a run used

chaos-lab's run record (the record each run already writes) gains a `plugins` section: every plugin
digest from `chaos-lab.lock`, the `kind-compose.lock` of the environment it ran, and the output of
`kind-compose version`. One record says exactly what ran.

Homebrew cannot install a particular version of kind-compose, so kind-compose is also published to
GHCR as an artifact. CI that needs an exact kind-compose version fetches it from there. Brew remains
the normal install.

### CI

CI caches the plugin directory, keyed on the hash of the lock files, so a frozen run does not
download every plugin on every run:

```yaml
- uses: actions/cache@v4
  with:
    path: ~/.local/share/plugin-registry/plugins
    key: plugins-${{ runner.os }}-${{ hashFiles('**/chaos-lab.lock', '**/kind-compose.lock') }}
```

### Shared clusters

kind-compose lets several projects share a cluster. Two of them can lock different kind-aws versions,
and both would manage the same cluster-wide components: CoreDNS sections, add-ons, controllers.

kind-aws records, in the cluster's own state, which version owns each cluster-wide component.

- A **different major** version is refused, naming both versions and the project that holds the
  other.
- A **newer minor or patch** version upgrades the component in place and records itself.
- An **older** version uses the component as it is and changes nothing.

### Teardown uses the version that set up

An `update` between `up` and `down` would otherwise have one version tear down what another created.
The environment's state records the digest of the plugin that created it. `down` runs that digest
from the plugin directory. If it no longer has it, `down` fails and names the version to fetch.
`cache prune` keeps any digest that a standing environment on this machine still records: the host
lists them through `Host.InUse`.

## Compatibility

- **Protocol versions.** A host accepts plugin protocol N and N−1. A protocol bump is a major version
  of the plugin contract. A plugin whose protocol the host does not accept is refused at `init`,
  naming both versions, never at the handshake in the middle of a run.
- **Breaking-change checks.** The repositories that define plugin contracts (chaos-lab's `.proto`
  files, and kind-compose's once it has them) run a protobuf breaking-change check in CI, such as
  `buf breaking` against the last release. A breaking change fails CI unless it comes with the
  protocol bump.
- **The kind-compose range.** CI in each provider tests against a small matrix: the oldest and newest
  kind-compose its range allows. A kind-compose release that breaks a provider is caught there.
  Users see the `init` check's message instead of a failure mid-run.
- **`minHostVersion`** turns "this plugin needs a newer host" into one sentence naming the upgrade. A
  development build of a host is never blocked by it.
- **Proxies.** Every fetch honors `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`.

## Distribution

### Use a registry, do not run one

| Need | Here |
|---|---|
| Storage | GHCR, as OCI artifacts |
| Versions | The OCI tags list for each plugin |
| Download | The OCI distribution API, anonymous for public packages |
| Integrity | Digests, checked on every fetch and before every run |
| Authenticity | cosign keyless signatures, verified offline |
| Discovery, yanking | The index, an OCI artifact |
| Auth | None for public packages: an anonymous token from `https://ghcr.io/token`, no credentials |

Nothing here costs money or needs a server. A pinned project never contacts the registry.

**Rate limits.** GitHub documents no anonymous pull limit for GHCR, and none of the responses
measured carried a rate-limit header. Undocumented is not unlimited, so three things keep the pull
volume low: a pinned project pulls nothing it has cached, CI caches the plugin cache (see *CI*), and
a host uses `GITHUB_TOKEN` for registry requests when it is set, so CI pulls are authenticated. The token
goes only to `ghcr.io`, over HTTPS (`source.Options.TokenHost`): a mirror, or a publish destination, on
any other host is reached anonymously even when it asks for credentials, so a mirror cannot collect it.

### Publishing

Each plugin's existing release (release-please, then GoReleaser) builds the binaries and attaches
them to the GitHub release. A separate workflow in the plugin's repository, `publish-plugin.yml`,
then publishes them as a plugin. It runs on the release's `published` event, so it runs **at the
tag**: its OIDC identity, and so the certificate's subject, ends in `@refs/tags/v<version>` (or,
for a plugin released as one module of several, `@refs/tags/<dir>/<name>/v<version>`), which is
what a host requires. (The release itself runs from release-please's push to `main`, so a
signature made there would carry `@refs/heads/main` and no host would accept it.) It:

1. waits for the release's archives and `checksums.txt`, and checks them against it;
2. runs `plugin-registry publish`, which assembles the image index from the per-platform binaries,
   refuses if the version already exists with other content, pushes it with the workflow token,
   signs it keyless and attaches the bundle;
3. triggers the index rebuild, with the release GitHub App's token. The index workflow's schedule
   is the backstop when the trigger fails.

The shared module provides the command, so every repository publishes the same way. A new GHCR
package starts private, and is made public once, by hand, in the package's settings page when the
first version is published. The REST API cannot change a package's visibility (measured: its
package endpoints are read, delete and restore only). Until then, and before the first publish,
GHCR answers the package with 403, and the index build skips it with a warning.

## Migration

Existing users have kind-compose-provider and k3s-provider installed by brew, on `PATH`.

- A config with no `requires:` behaves exactly as today: plugins come from `PATH`.
- Once a project locks a plugin, `init` names any brew-installed copy of it and prints the
  `brew uninstall` line. The locked copy is used either way.
- One release after the registry ships, the provider formulas are deprecated in the tap, with a
  message pointing at `chaos-lab init`.
- kind-compose-provider's `internal/kindaws` and k3s-provider's direct kind-aws calls are removed in
  the release that moves them to a kind-aws target.

## Phase 1: the plan

1. **The shared module**, in this repository:
   - addresses, versions and constraints;
   - the lock file, with file locking and frozen mode;
   - the digest-keyed cache;
   - anonymous OCI fetch, with digest checks;
   - offline signature verification;
   - the resolver, including the every-platform rule;
   - mirrors, the index client, `publish` and developer mode.

   Tests cover offline resolution with the registry deleted, a moved tag refused by `update`, a
   protocol mismatch refused at `init`, a missing platform never locked, and frozen mode refusing to
   write.
2. **chaos-lab as a host:** `requires.providers`, auto-resolve, the commands above, the run record's
   `plugins` section, and the kind-compose prerequisite check.
3. **Publishing:** kind-compose-provider and k3s-provider publish to GHCR from their release
   workflows. Then the index workflow.
4. **The kind-aws target contract**, written and reviewed.
5. **kind-compose as a host**, and kind-aws as its first provider: the target contract, cluster
   ownership and teardown state, and `plugin exec`.
6. **Moving the providers:** kind-compose-provider and k3s-provider reach kind-aws through
   kind-compose, then the provider formulas are deprecated.

## Fragments

> **Deprecated.** Fragments moved to [stack-fragments](https://github.com/blairham/stack-fragments),
> which owns the format, resolution, the lock and a registry protocol, and resolves through its own
> plugin, `blairham/stack/fragment-resolver/default`. This module's fragment API (`host`'s
> `FragmentUse`, `EnsureFragments`, `UpdateFragments` and `Fragment`, `hostcmd.Options.Fragments`,
> `publish.Fragment`) is marked `Deprecated:` and `publish fragment` warns. Everything below still
> works, unchanged, for hosts and repositories that have not moved yet; it is removed only after
> they have.

Fragments, shared parameterized service definitions, are designed in kind-compose
(`blairham/kind-compose`, `docs/design-fragments.md`). There a **source plugin**, a second kind-compose
plugin kind beside target providers, renders them into compose services. chaos-lab never sees one.

What this module owes them is small and stays generic:

- **One more artifact type,** config media type `application/vnd.blairham.fragment.config.v1+json`,
  with a single platform-independent manifest. It is signed, published, indexed and pinned by digest
  as a plugin is, in a `fragments:` section of the same lock file.
- **Transitive resolution** through the config's `requires.fragments`, with one version per address
  across the graph: a conflict is an error naming both requirers.
- **Required plugins are checked, never added.** A fragment's `requires.plugins` are compared with the
  project's requirements and a missing one is reported, as a missing prerequisite is. Resolving a
  fragment never writes a plugin into the lock.

The module knows nothing of inputs, layers or rendering.

### The artifact

A fragment version is one OCI **image manifest**, not an index: config
`application/vnd.blairham.fragment.config.v1+json`, and one layer,
`application/vnd.blairham.fragment.content.v1.tar`, holding the fragment's files. Only a renderer
reads the layer. The config is everything a host reads:

```json
{
  "name": "kafka",
  "version": "2.1.0",
  "schema": 1,
  "requires": {
    "fragments": {"zk": {"from": "kind-compose/fragment/zookeeper", "version": "^3"}},
    "plugins": {"kind-compose/provider/kind-aws": "^0.9"}
  }
}
```

- A three-segment `from` takes the requiring fragment's registry and namespace, since a fragment
  usually requires its publisher's own fragments. A short plugin address takes the host's namespace,
  where its plugins are published.
- `plugin-registry publish fragment` pushes and signs one version, with the same keyless or dev-key
  signing and the same resume-after-a-failed-signature rule as `publish`. The signature is over the
  manifest, from the release tag: the repository's `v<version>`, so the fragment versions with its
  repository, or its own `<name>/v<version>`, so it versions alone. A workflow named
  `publish-fragment.yml` may sign it. Moving a fragment from one to the other changes its signer,
  which `update` shows like any signer change.
- `index build` lists a fragment the catalog names with its manifest digest and no platforms.

### The lock

```yaml
fragments:
  ghcr.io/acme/kind-compose/fragment/zookeeper:
    version: 3.1.0
    digest: sha256:…            # the manifest
    requiredBy:
      project#coord: "^3"
      ghcr.io/acme/kind-compose/fragment/kafka#zk: "~3.1.0"
    signer: {issuer: …, identity: …}
```

- `requiredBy` records every requirement on the pin, keyed `<requirer>#<name>`: `project` and the
  instance name for the project's own, or the requiring fragment's address and the name it gives the
  dependency. Every constraint allows `version`, and the lock is refused if one does not.
- A lock with no fragments has no `fragments:` key, so no existing lock changed.
- **Frozen mode** refuses any difference from what resolution would produce: a missing pin, a pin a
  requirement no longer allows, a changed `requiredBy`, or a pin nothing requires any more.

### Resolution

`Host.EnsureFragments` takes the project's instances (name, address, constraint):

1. **A backtracking search.** Fragments are chosen one address at a time, in address order. Each
   address's candidates are its pin first, if the run keeps pins (`EnsureFragments`) and every
   requirement allows it, and then every other version every requirement allows that the index has
   not yanked, newest first. The registry is read only once the pin has failed, so a project whose
   pins still answer resolves without opening a source. Choosing a version adds its requirements; a
   choice that rules out an earlier one is undone and the next candidate tried, back up to the
   earliest choice. So when a newer kafka needs a zookeeper the project forbids, an older kafka is
   tried. If an answer exists, it is found, and it prefers pins and then newer versions in address
   order. A graph with no answer is an error naming every requirement on the first fragment found
   with no version left. The search gives up after trying 10,000 versions. A cycle (two fragments
   requiring each other) is fine, since a fragment already chosen is checked, not chosen again.
2. **Every new pin is verified,** with the same trust policies as plugins, and refused on a moved tag
   or a digest the index disagrees with.
3. **The lock's fragments are replaced** with exactly the resolved set. A pin nothing requires any
   more is removed and reported.
4. **Files are fetched** for every pin, so a pinned project renders offline. `cache prune` keeps
   every blob a fragment pin names.
5. **Plugins are checked.** Each `requires.plugins` entry must be among the project's requirements,
   and its pin, if it has one, must be a version the fragment allows. Every unmet one is reported in
   one `ErrFragmentPlugins` error, after the lock is written.

A host that sets `hostcmd.Options.Fragments` gets this from the shared commands. `init` pins
fragments after plugins (and, frozen, only checks them), and `update` moves both. `update <address>`
moves only what it names, by each address's kind.

## Measured facts

Measured 2026-12-18 with anonymous requests only:

| Question | Answer |
|---|---|
| Immutable tags on GHCR | None, for any account type; no API for it. Community discussion #181783 is the open request |
| Anonymous pull | Works: anonymous token from `ghcr.io/token`, then tags list, manifests and blobs (blobs redirect to `pkg-containers.githubusercontent.com`) |
| Anonymous rate limits | Undocumented; no rate-limit headers on any response |
| OCI referrers API | Not served (404 `MANIFEST_UNKNOWN` for an existing subject); the cosign tag convention works |
| Custom config media types | Accepted and served anonymously (Helm charts, Flux artifacts) |
| Package visibility by API | Not possible; the package settings page only |
| Read after write | Not guaranteed: a manifest read by digest just after its push can be a 404 (three publishes in CI on 2026-12-22, each fine on a re-run). So a publish tags by pushing the manifest again under the tag (`PushReference`), never by reading it back (oras's `Tag`), and retries a 404 four times over 15s (#24) |

## Open questions

- **Does GHCR keep the OCI 1.1 `artifactType` field?** Unverified; it needs an authenticated test
  push. Nothing relies on it.
- **GHCR's anonymous pull limit** is undocumented. If it is ever hit, the mitigations above are the
  answer, not a change of registry.
- **The kind-aws target contract,** in full: the calls, the descriptions it returns, and the
  ownership and teardown state it records in the cluster. Answered: kind-compose's
  `docs/design-target-providers.md`, built in kind-compose 0.6.0 and served by kind-aws.
