# plugin-registry

A shared way to distribute and compose the pieces that chaos-lab, kind-compose and kind-aws are
built from:

- **providers**: versioned, signed plugin binaries that add a capability to a tool;
- **fragments**: versioned, parameterized configuration that the owner of a service publishes, so
  every project that needs it pulls one definition instead of keeping a copy. kind-compose renders
  them through a source plugin; the design is kind-compose's `docs/design-fragments.md`.

Both are OCI artifacts, pinned by digest in a lock file, and resolved offline once pinned.

Status: design. See [docs/design.md](docs/design.md). There is no code yet.

## License

Apache-2.0. See [LICENSE](LICENSE).
