# plugin-registry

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

## License

Apache-2.0. See [LICENSE](LICENSE).
