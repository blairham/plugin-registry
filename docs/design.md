# Design: providers, fragments and configuration overrides

**Status:** DRAFT, for review. Nothing here is implemented.
**Applies to:** chaos-lab, kind-compose, kind-aws, and the plugins that serve them
(kind-compose-provider, k3s-provider, scenarios, extensions).
**Code (planned):** this repository, as one Go module the three tools import.

## Summary

Three things, designed together because each needs the others:

1. **Providers.** Plugin binaries that add a capability to a tool. They are published as signed OCI
   artifacts, declared by version in a project's config, resolved by `init`, pinned by digest, and
   run from a shared cache.
2. **Fragments.** Parameterized configuration that the owner of a service publishes, so every
   project that needs that service pulls one definition instead of keeping its own copy. A fragment
   declares `inputs:`; a consumer supplies `with:` and can reach nothing else. A fragment can require
   other fragments **and providers**, so pulling in a service also pulls in the binaries it needs.
3. **A configuration model** that replaces untyped overlay files with named layers in a fixed order:
   inputs, features, profiles, patches and local overrides. Each layer has one job. A `why` command
   shows which layer set any value.

Distribution is a registry that already exists (GHCR). This design adds no service to run.

## The problem

### Plugins are found, not resolved

chaos-lab finds a provider as a binary named `<name>-provider`, by `PATH` lookup
(`internal/host/provider.go`), and does the same for scenarios and extensions. Each plugin is
installed by hand, one Homebrew formula at a time. The versions that work together are written down
only in prose: a provider release note says it "requires chaos-lab v0.1.0". So:

- Two machines can run the same scenario against different provider versions. Nothing records it,
  and nothing reports it.
- CI installs what the newest formula happens to be on the day it runs.
- A plugin that speaks an older plugin protocol fails at the gRPC handshake, mid-run, with an error
  about a cookie rather than a version.

kind-aws has the opposite problem. Its stand-ins (RDS, ElastiCache, MSK, S3, ECR, Pod Identity,
ALB/ACM) are built into the binary. A new stand-in, or a fix to one, is a release of all of kind-aws.
A project that needs only S3 still carries the rest.

### Environment definitions are copied

The definition of how to run a service is restated wherever it is needed:

- in each project's compose files;
- in each project's `kind-aws.yml` sections;
- in each chaos-lab scenario's declared environment (its RigSpec knobs).

The copies drift. Every copy still parses, renders and comes up Ready, so nothing reports the drift
and nothing corrects it.

### Overrides are untyped deep merges

Today, varying an environment means layering files (repeated `-f`, compose's own layering, overlay
files that extend a base). A deep merge has five structural problems:

1. **It cannot delete.** An overlay can add or change keys but never remove one. Lists are replaced
   whole, so adding one entry to a `depends_on` restates the list, and the restated list goes stale.
   A placement block published in a shared file pins every consumer, with no way back.
2. **It is unscoped.** Any overlay can touch any key of any service, including services the overlay's
   author does not own. That is how copies drift key by key.
3. **The owner does not own its toggles.** Turning a feature on means writing that service's
   environment variable names from outside it. When the owner renames one, the toggle silently stops
   working.
4. **Order and identity are implicit.** The result depends on `-f` order, and an overlay that sets the
   environment's name takes over a different environment.
5. **It has no provenance.** Nothing answers "which file set this value, and what did it replace".

## Goals

- One definition per service, published by its owner, consumed by version.
- No upstream change reaches a consumer without a reviewable diff in the consumer's repo.
- Every plugin and fragment a project runs is pinned by content digest. A pinned project resolves
  offline.
- Overrides are typed, scoped, ordered and explainable.
- Nothing new to operate: no registry server and no database.
- Each tool keeps its own config file and CLI; the shared module supplies the mechanism.

## Non-goals

- **No automatic updates.** "Everyone gets the update" is reached through `update` and a committed
  lock diff, never by floating.
- **No free-form deep merge into a fragment.** It is the mechanism that produces the drift this
  design exists to stop. See *Patches* for the escape hatch.
- **Not a Terraform interface.** Real infrastructure modules wrap services in networking, IAM and
  encryption that a local stand-in cannot emulate. Configuration stays AWS-shaped and declarative.
- **No registry service** (see *Distribution*).
- **No in-process plugins.** Go `plugin`, WASM and exec-and-parse-stdout are out. Plugins stay
  hashicorp/go-plugin over gRPC, as chaos-lab's are.

## Concepts

| Term | Is | Owned by |
|---|---|---|
| **Provider** | A plugin binary for one tool and one plugin kind | Its repo |
| **Fragment** | A parameterized piece of configuration: inputs in, config out | The repo of the service it describes |
| **Input** | A typed parameter a fragment declares | Fragment owner declares it, consumer sets it |
| **Feature** | A named, optional part of a fragment: an overlay plus its own requirements | Fragment owner |
| **Profile** | A named selection of fragments, features, input values and placement | Consumer |
| **Patch** | An explicit edit to rendered config, outside a fragment's interface | Consumer, and flagged |
| **Placement** | Where and how a run happens: a chaos-lab mode, a kind-compose target, a cluster | The invocation |
| **Lock** | The digest each provider and fragment is pinned to | Consumer, committed |

## Addresses and versions

Every artifact has one address:

```
[<registry>/]<namespace>/<tool>/<kind>/<name>        providers
[<registry>/]<namespace>/fragments/<name>            fragments
```

- `<registry>` defaults to `ghcr.io`, and `<namespace>` to the tool's configured default
  (`blairham`). So `chaos-lab/provider/kind-compose` is
  `ghcr.io/blairham/chaos-lab/provider/kind-compose`.
- `<tool>` is `chaos-lab`, `kind-compose` or `kind-aws`. `<kind>` is a plugin kind that tool defines
  (see *Plugin kinds*).
- A version is spelled one way: `X.Y.Z`. There is no leading `v` (`1.2.0` and `v1.2.0` would be two
  tags for one version), no channel tag (`latest`, `dev`), and no `+build` (not a legal OCI tag
  character).
- A constraint is an exact version, a semver range (`^1.2`, `~1.2.3`, `>=1.0 <2`), or `latest`,
  meaning the highest release. A constraint is only read by `init` and `update`. Every other command
  reads the lock.
- The **digest is the pin**, never the tag. A re-pointed tag cannot change what a locked project
  runs, because the client verifies every manifest and blob against the locked digest.

## Providers

### Plugin kinds

| Tool | Kind | Today | After |
|---|---|---|---|
| chaos-lab | `provider` | `<name>-provider` on `PATH` | Resolved by address |
| chaos-lab | `scenario` | `<name>-scenario` on `PATH`, or the exec bridge | Resolved by address |
| chaos-lab | `extension` | `<name>-extension` on `PATH` | Resolved by address |
| kind-aws | `service` | Built in: rds, elasticache, msk, s3, ecr, pod-identity, alb | One provider per stand-in, with a contract for install, status and uninstall into a namespace |
| kind-compose | `target` | Built in: kind, context, vcluster | Later, if ever. Listed so the address scheme has room for it |

A kind is defined by its tool: a gRPC contract, a go-plugin handshake (protocol version and cookie),
and a dispense key. Handshakes stay where they are today (chaos-lab's in `pkg/chaos/plugin.go`).

### The artifact

A provider version is an OCI **image index** with one manifest per platform (`linux/amd64`,
`linux/arm64`, `darwin/amd64`, `darwin/arm64`).

- The index carries an artifact type, `application/vnd.blairham.plugin.v1`, so a provider is never
  mistaken for a container image.
- Each manifest's config, `application/vnd.blairham.plugin.config.v1+json`, says what the binary is:

  ```json
  {
    "tool": "chaos-lab",
    "kind": "provider",
    "name": "kind-compose",
    "version": "0.2.0",
    "protocol": 1,
    "minToolVersion": "0.5.0",
    "platform": {"os": "darwin", "architecture": "arm64"}
  }
  ```

- Its one layer is the binary as built, uncompressed, so the layer digest is the digest of the file
  that runs.
- Annotations carry the source repo, the commit, and the release URL.

`protocol` is checked against the tool's handshake **at `init`**, so a mismatch is an error naming
the versions, before any run. `minToolVersion` turns "this provider needs a newer tool" into one
sentence naming the upgrade. A dev build of the tool (`dev`, a bare commit) is never blocked by it.

### Declaring and running

Each tool's config gains a `requires:` block, beside what it already has:

```yaml
# chaos-lab.yaml
requires:
  providers:
    chaos-lab/provider/kind-compose: "^0.2"
    chaos-lab/provider/k3s: "^0.1"
    chaos-lab/scenario/hard-kill: "1.0.3"
default-mode: local
modes:
  local:     {provider: kind-compose, options: {target: kind}}
  container: {provider: k3s}
```

A mode still names a provider by its short name. The `requires:` entry is what says which one, at
which version.

At run time, a plugin is found in this order:

1. **A dev override:** `<TOOL>_PLUGIN_DIR`, or `dev_overrides:` in the user's tool config, mapping an
   address to a local binary. An override is announced on every run, the way an unpinned dependency
   should be.
2. **The lock:** the binary at the locked digest in the cache.
3. **`PATH`,** only for a plugin that is neither required nor locked. That is today's behaviour, kept
   so that no existing setup breaks on the day this lands. Once a project has a lock, a plugin on
   `PATH` that the lock does not name is a warning.

### Cache

`$XDG_CACHE_HOME/blairham/plugins/` (default `~/.cache/blairham/plugins/`) is keyed by digest and
shared by all three tools. So kind-compose-provider, pulled by chaos-lab, and a kind-aws service
provider, pulled by kind-compose, each download once. Entries are immutable. Their digest is checked
when written, and again when the cache holds a file a run is about to exec. `<tool> cache prune`
removes what no lock on this machine names.

## Fragments

### The document

The owner publishes a fragment from its own repo, beside the code it describes:

```yaml
apiVersion: blairham.dev/v1alpha1
kind: Fragment
name: kafka
minToolVersions: {kind-compose: "0.4.0", chaos-lab: "0.6.0"}

inputs:
  brokers:   {type: int, default: 1}
  clusterId: {type: string, default: local}
  version:   {type: string, default: "3.9.1"}

requires:
  fragments:
    - source: fragments/zookeeper-free-kraft      # one fragment, its own inputs
      version: "^1.0"
      with: {clusterId: "${input:clusterId}"}
  providers:
    kind-aws/service/msk: "^0.3"                  # needed by the aws: section below

# The sections a fragment may carry. Each one is read only by the tool that owns it.
services:          # compose services, read by kind-compose
  kafka:
    image: "apache/kafka:${input:version}"
    environment:
      KAFKA_NODE_ID: "1"
      CLUSTER_ID: "${input:clusterId}"

aws:               # kind-aws.yml sections, read by kind-aws
  msk:
    - name: "${input:clusterId}"
      numberOfBrokerNodes: "${input:brokers}"

chaos:             # chaos-lab components: labels, ports, readiness
  components:
    kafka: {selector: {app: kafka}, ports: [9092]}

features:
  sasl:
    requires:
      providers: {kind-aws/service/msk: "^0.3"}
    inputs:
      user: {type: string, default: app}
    overlay:
      services:
        kafka:
          environment:
            KAFKA_SASL_ENABLED_MECHANISMS: SCRAM-SHA-512
            KAFKA_SASL_USER: "${input:user}"
```

### A fragment carries the contract, never the placement

The top-level keys are an **allowlist**: `apiVersion`, `kind`, `name`, `minToolVersions`, `inputs`,
`requires`, `features`, and the tool sections (`services`, `aws`, `chaos`). The tool sections are
held to their own allowlists. An allowlist rather than a denylist, because a key nobody thought of is
harmless if it has to be added before it works, and dangerous if it merges into every consumer by
default.

Excluded, because they belong to the invocation: kind-compose `targets:`, chaos-lab `modes:`,
cluster and context names, namespaces, registries, node selectors and tolerations, kind-aws node
groups, and any per-service scheduling. One service runs the same way on a laptop's kind cluster and
on a shared EKS cluster. Only the caller knows which, so only the caller says.

### Consuming

A consumer names it in the tool's config:

```yaml
# kind-compose.yml
use:
  - source: fragments/kafka
    version: "^2.1"
    with: {brokers: 3}
    features: [sasl]
```

Rendering happens **before** any merge: `${input:…}` is substituted into the fragment's own YAML,
and the result is checked against the fragment's input types. Tool-specific placeholders that resolve
later (a namespace, a run id) pass through untouched.

### Requirements

- A fragment requirement resolves, pins and locks exactly like a `use:`. A provider requirement
  resolves and locks exactly like a `requires.providers` entry. So a consumer that uses `kafka` gets
  the MSK stand-in provider in its lock without naming it.
- **Merge order:** requirements first, depth-first, then the fragment. A fragment wins over what it
  requires.
- **Boot order is derived:** every service in a fragment depends on every service its requirements
  contribute. `order: false` on a requirement brings it in with no edge, for a peer that is dialled
  lazily.
- **Two versions of one fragment in a project is an error** naming both paths. Resolving the diamond
  by position would produce config neither author wrote. The check compares digests, so two tags on
  one digest are not a conflict.
- **One fragment, one set of inputs, per project.** A fragment reached twice with different inputs
  (defaults applied first) is an error naming both paths. Otherwise both copies would render, and
  the later one would silently win.
- A requirement cycle is an error naming the chain.

### Bounds

A rendered fragment is bounded by **shape**, not file size: a node count, an emitted-text size and a
depth limit. These are checked on the parse tree before decoding (aliases counted), and again after
substitution. A small YAML file can expand by orders of magnitude through anchors and aliases.
Published fragments are also capped in bytes.

## The configuration model

This replaces overlay files for anything that comes from a fragment. A project's own compose files
keep compose's layering, because a deep merge is fine for a file you own.

### The layers

Lowest to highest. The order is fixed and does not depend on file order or flag order.

| # | Layer | Written by | Can do |
|---|---|---|---|
| 1 | Fragment defaults | Fragment owner | Everything in the fragment |
| 2 | Required fragments | Their owners | Their own contracts, merged before the requiring fragment |
| 3 | **Features** | Fragment owner | A named overlay plus its own requirements and inputs |
| 4 | **Profile** | Consumer repo | Select fragments, features, input values, placement |
| 5 | **Patches** | Consumer, flagged | Explicit operations on rendered config |
| 6 | **Local** | One engineer | Inputs and features only; gitignored |
| 7 | CLI | The invocation | `--set`, `+feature`, `-p profile`, mode or target |

Within the same input, a higher layer wins. Inputs are the same values at every layer, so "set
brokers to 3" means the same thing in a profile, in the local file and on the command line.

### Inputs

Inputs cover most of what overlays are used for today: a version, a count, a flag, a hostname.

```sh
kind-compose up --set kafka.brokers=3 --set kafka.version=4.0.0
kind-compose up -f values.yaml        # input values only: a file of `<fragment>.<input>: value`
```

chaos-lab's existing knobs (`--set component=api`, a RigSpec's `<component>.<knob>`) are inputs by
this definition. They gain types and a declaration, not a new spelling.

### Features

A feature is the owner's answer to "turn X on". The owner keeps the variable names it sets, so
renaming one is a change in one repo, reviewed there:

```sh
kind-compose up +kafka.sasl
chaos-lab run -s HardKillRecovery -mode local +kafka.sasl
```

- A feature can declare `conflicts: [other]`, and enabling both is an error, not a merge.
- A feature's requirements resolve and lock like the fragment's own.
- A feature is off unless something selects it: a profile, the local file, or the CLI.

### Profiles

A profile replaces an overlay file that defines a variant of the environment. It is a **selection**,
not a file merged on top:

```yaml
# kind-compose.yml
profiles:
  perf:
    use: [fragments/kafka, fragments/api]
    features: [kafka.sasl]
    set: {kafka.brokers: 3, api.replicas: 4}
    placement: dev          # a target name; for chaos-lab, a mode
  perf-big:
    extends: perf           # unions selections; later `set` values win
    set: {kafka.brokers: 6}
```

- `extends:` between profiles unions their fragment and feature lists and layers their `set:` maps.
  It never deep-merges config.
- A profile cannot set the environment's identity. The environment is named from the project and the
  profile (`<project>-<profile>`), so two profiles never land on one environment, and `down -p perf`
  addresses what `up -p perf` made.
- With no `-p`, a project uses its `default-profile`. With no profiles at all, it uses its `use:`
  list as written, so existing configs work unchanged.

### Patches

A patch is the escape hatch for what the interface does not offer. It is explicit about the
operation, and it is visible:

```yaml
patches:
  - target: services.kafka.environment.KAFKA_LOG_RETENTION_HOURS
    op: set
    value: "1"
    reason: "perf runs fill the disk otherwise"
  - target: services.api.depends_on
    op: remove
    value: redis
  - target: services.api.ports
    op: append
    value: "9100:9100"
```

- The operations are `set`, `delete`, `append` and `remove` (a list element, by value). Two of
  them, deleting a key and editing a list without restating it, are impossible in a deep merge.
- A `target` is a path in the rendered config. A patch whose target does not exist is an error, not
  a no-op. So when `update` moves a fragment and its key moves, the patch fails loudly instead of
  silently doing nothing.
- A patch that edits a service from a fragment the project does not own is **allowed but flagged**.
  `render` and `up` print each one with its `reason`, and `update` prints them beside the fragment's
  diff. A flagged patch that keeps appearing is a request for an input or a feature, and the flag is
  how its owner hears about it.
- Patches cannot change placement: the allowlist above applies to them too.

### Local overrides

`.kind-compose.local.yaml`, `.chaos-lab.local.yaml` and `.kind-aws.local.yaml` are gitignored, and
hold one engineer's input values and features. Patches are not allowed there. A personal patch is
exactly the invisible drift this design removes.

### Provenance

- `<tool> why <path>` lists every layer that touched a value, in order, and which one won:

  ```
  $ kind-compose why services.kafka.environment.CLUSTER_ID
  fragments/kafka@2.1.0 (sha256:4f1c…)   default   local
  profile perf                           input     clusterId=perf
  --set kafka.clusterId=mine             input     mine        <- wins
  ```

- `<tool> render [-p profile]` prints the final config offline. `render --diff -p a -p b` compares
  two profiles. `update` prints the rendered diff of what each moved pin changes.

## Lock file

One lock per project, committed, shared by every tool that runs in the project:
`plugins.lock.yaml`.

```yaml
version: 1
providers:
  ghcr.io/blairham/chaos-lab/provider/kind-compose:
    version: 0.2.0
    constraint: "^0.2"
    digest: sha256:9a3e…                 # the image index
    platforms:
      darwin/arm64: sha256:1b7d…         # each manifest, so a lock made on a Mac verifies on CI
      linux/amd64:  sha256:c0e2…
fragments:
  ghcr.io/blairham/fragments/kafka:
    version: 2.1.0
    constraint: "^2.1"
    digest: sha256:4f1c…
    via: [kind-compose.yml]              # who asked; requirements say which fragment pulled them in
```

- `init` resolves what the lock lacks. `update [address…]` moves pins within their constraints and
  prints what moved. Every other command reads the lock and nothing else.
- A pinned entry missing from the cache is fetched **at its digest**. `--offline` refuses to fetch
  anything.
- Every platform's digest is locked, so a lock written on one OS verifies on all of them.
- `update` prunes entries nothing references, including requirements no longer required.

## Distribution

### Use a registry, do not run one

Every function a registry service would provide is already available:

| Function | Here |
|---|---|
| Storage | GHCR, as OCI artifacts |
| Version listing | The OCI tags list for the repository |
| Download | The OCI distribution API |
| Integrity | Digests, verified on every fetch |
| Authenticity | cosign keyless signatures, verified at `init` and `update` |
| Auth | Public packages need none; private ones use the engineer's own `docker login` or `gh auth` |
| Publish validation | CI in the owning repo, before the push |
| Browse | `<tool> providers list`, `<tool> fragments list` |

A pinned project never contacts the registry at all. With GHCR down, `up` and `run` still work,
because resolution is from the lock and the cache.

### Publishing

- **Providers:** the existing GoReleaser release builds the binaries. A release step pushes the
  image index (with `oras`, or a `publish` subcommand of this module) and signs it with cosign from
  the release workflow's OIDC identity. Homebrew formulas stay, for the tools themselves. Providers
  stop needing formulas once the tools resolve them.
- **Fragments:** CI in the owning repo runs `<tool> fragments publish` on every merge to `main`.
  - It validates first: parse, allowlist, input types, a render with defaults, and the shape limits.
  - An unchanged fragment is a no-op that exits 0. "Unchanged" means byte-identical after the
    rewrite described next.
  - A changed fragment takes the next patch version, and a new one starts at `0.1.0`. `--version`
    overrides that, for the root fragment only.
  - **A fragment requiring a sibling from its own repo** (`source: self`, plus a path) is published
    as a closure, depth-first. The published bytes name each sibling by its published address and
    exact version. A requirement's new version therefore moves every fragment that requires it.
  - The working tree keeps `source: self`, so the owning repo runs what it is editing, while
    consumers pin published versions.
- **The artifact** for a fragment is one manifest, with config media type
  `application/vnd.blairham.fragment.config.v1+json` and one uncompressed layer holding the
  publisher's exact bytes, so comments survive. Annotations carry the source repo, commit and path.

### Signatures and identity

`init` and `update` verify each artifact's cosign signature against the identity the project trusts:

```yaml
# chaos-lab.yaml
trust:
  - namespace: blairham
    issuer: https://token.actions.githubusercontent.com
    identity: ^https://github\.com/blairham/[^/]+/\.github/workflows/release\.yml@refs/tags/
```

The default trust is the tool's own namespace. A third-party namespace has to be trusted explicitly,
and resolving one that is not trusted is an error, not a prompt.

## Per-tool integration

### chaos-lab

- `requires.providers` in `chaos-lab.yaml` replaces installing providers, scenarios and extensions
  one formula at a time. Modes still name a provider by its short name, so `modes:` is unchanged.
- A mode is the chaos-lab spelling of placement. A profile's `placement:` names a mode.
- A scenario's declared environment uses fragments: `use: [fragments/kafka]` with `with:`. Its
  existing `<component>.<knob>` keys stay valid, because they are inputs of the components it
  declares inline.
- The `chaos:` section of a fragment gives chaos-lab the component labels, ports and readiness it
  currently reads from provider options, so a provider stops restating them.

### kind-compose

- `use:`, `profiles:`, `patches:` and `requires:` join `kind-compose.yml`. `compose:` layering stays
  for the project's own files and is merged after rendered fragments, as the most-owned layer.
- `x-kind-compose` stays for the project's own services. On a service that comes from a fragment, it
  is a patch, and it is flagged like one.
- A fragment's `aws:` section is handed to kind-aws when the target has kind-aws services.

### kind-aws

- The stand-ins become `service` providers, one per AWS service, behind a contract that already
  exists in practice: install into a namespace, status, and uninstall, each idempotent, plus the
  CoreDNS section each one owns.
- `kind-aws.yml` gains `requires.providers` and `use:`. A fragment's `aws:` section is a set of
  `kind-aws.yml` sections, held to the same per-service schema the stand-in's provider declares.
- The cluster layer (node groups, load balancer controller, registry mirror) stays in the kind-aws
  binary. It is placement, not a service.

## Rollout

Each step lands on its own, and a project with no `requires:`, `use:` or lock behaves exactly as
today.

1. **This module:** addresses, constraints, the lock, the cache, OCI fetch and verify. Tests cover
   offline resolution with the registry deleted, a re-pointed tag ignored by a locked consumer, and
   a protocol mismatch refused at `init`.
2. **chaos-lab providers:** `requires.providers`, `init` and `update`. kind-compose-provider and
   k3s-provider publish as OCI artifacts from their existing release workflows. `PATH` keeps working.
3. **Fragments in kind-compose:** `use:`, inputs, `fragments publish`, `why` and `render`. The first
   fragment is the simplest shared service, so the mechanism is exercised without also relitigating
   a complicated service.
4. **The configuration model:** features, profiles, patches and local files, in kind-compose first.
   Then in chaos-lab, where modes become profile placement.
5. **kind-aws service providers:** split the stand-ins one at a time, starting with S3 (the most
   self-contained). The `aws:` fragment section lands with the first split.

## Open questions

- **GHCR has no immutable-tag setting.** Immutability here rests on three things: refusing to publish
  an existing tag, verifying digests, and locking by digest. A re-pointed tag can mislead only a
  consumer resolving for the first time, and the signature check covers that case. Is that enough,
  or should publishing also record each `version → digest` in a signed transparency entry (Rekor
  already holds one per cosign signature)?
- **One lock or one per tool?** A shared `plugins.lock.yaml` suits a project that runs all three
  tools. It also means two tools write the same file. That is safe while each tool writes only the
  entries its own config requires and keeps the rest; it needs a test that proves so.
- **Outputs.** A requirement cannot yet hand the requiring fragment an address (a broker list, a
  database host). So inputs such as `kafkaBootstrap` stay required, until there is a `provides:`
  mechanism with the same typing as `inputs:`.
- **Capability requirements** (`requires: {capability: object-storage}`), satisfied by any fragment
  that provides it, rather than by a named one.
- **The name.** "Fragments" and "providers" are generic and collide with nothing we ship. Before
  either becomes a CLI noun, check the collisions (GitHub, Homebrew, the tools' existing commands).
- **Yank.** There is no delete. A bad version is superseded by a new one, and consumers are
  unaffected until they update. Should `update` refuse a version marked bad, through an annotation
  on a later release?
