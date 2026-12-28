# plugin-registry documentation

| Page | For |
|---|---|
| [getting-started.md](getting-started.md) | Publishing a plugin to a layout on disk with a dev key, then resolving and verifying it as a host does. Run end to end, with its real output. |
| [reference/cli.md](reference/cli.md) | Every `plugin-registry` command and flag, the commands `hostcmd` gives a host, and the files and directories they use. |
| [design.md](design.md) | The design: addresses and versions, the artifact, resolution and the lock, the plugin directory, mirrors, trust and tag safety, the index, developer mode, fragments, the measured facts it rests on and its open questions. It is the source of truth: a change to behavior changes it in the same pull request. |

Outside this directory:

- [README.md](../README.md): what the module is, what works, and its known gaps.
- [SECURITY.md](../SECURITY.md): what is verified, how to verify a release's signed checksums, and
  how to report a vulnerability.
- [CONTRIBUTING.md](../CONTRIBUTING.md) and [CLA.md](../CLA.md).
- [CHANGELOG.md](../CHANGELOG.md): written by release-please from pull request titles.
- The Go API: [pkg.go.dev/github.com/blairham/plugin-registry](https://pkg.go.dev/github.com/blairham/plugin-registry),
  starting with `host` (what a host embeds) and `hostcmd` (its commands). The package-by-package
  map is in [AGENTS.md](../AGENTS.md#structure).
