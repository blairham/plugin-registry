# Command reference

Two sets of commands come from this module:

- [`plugin-registry`](#plugin-registry), the CLI release workflows and plugin authors run
  (`cmd/plugin-registry`). Hosts never need it.
- [The host commands](#host-commands) that `hostcmd` gives every host (chaos-lab, kind-compose),
  under the host's own name.

The help texts below are the commands' own, as `plugin-registry <command> -h` prints them in v0.6.1.

## plugin-registry

```text
Usage: plugin-registry [--version] [--help] <command> [<args>]

Available commands are:
    dev
    index
    publish    Publish and sign one plugin version
```

`--version` prints the release's version; a `go build` or `go install` from source prints `dev`.

Locations (`-to`, `-registry`) are one of:

| Location | Means |
|---|---|
| `ghcr.io` | The default. Read anonymously; a push sends `$GITHUB_TOKEN`, and no other host gets it. |
| `http://host:port` | A plain-HTTP registry, such as a local one. |
| `oci-layout:///abs/dir` | An OCI layout on disk. Nothing is pushed anywhere. |

Signing is keyless in a GitHub Actions job with `id-token: write` (the certificate names the
workflow), or with `-dev-key` and a key from `dev keygen`. A host trusts a dev key only for
artifacts read from a local layout.

### publish

```text
Usage: plugin-registry publish -address=<ns>/<type>/<name> -version=<X.Y.Z>
         -protocol=<n> -binary=<os>/<arch>=<path>... [options]

  Pushes the version as an image index with one manifest per binary, signs
  it, and attaches the signature. A version that already exists is refused,
  unless these are the same binaries, in which case publish signs what is
  there (how a release whose signing step failed is finished).

  In a GitHub Actions job with "id-token: write" it signs keyless, with the
  workflow's identity. With -dev-key it signs with a local key instead.

Options:
  -to=<location>              ghcr.io (default), http://host:port, or
                              oci-layout:///abs/dir. Pushes to ghcr.io use
                              $GITHUB_TOKEN; no other host gets it.
  -address=<address>          <namespace>/<type>/<name>: acme/cluster/provider/k3s,
                              or an older acme/<host>/<kind>/<name>.
  -family=<name>              The protocol family it serves (cluster-provider);
                              leave it out for an older <host>/<kind> plugin.
  -version=<X.Y.Z>            A leading v, as in a git tag, is dropped.
  -protocol=<n>               The protocol version it speaks (of its family).
  -binary=<os>/<arch>=<path>  One per platform; repeat it.
  -min-host-version=<X.Y.Z>   The oldest host release it runs under.
  -requires=<name>=<range>    A prerequisite tool and its version range; repeat.
  -dev-key=<path>             Sign with this private key (dev keygen makes it).
```

### publish fragment

```text
Usage: plugin-registry publish fragment -address=<ns>/<host>/fragment/<name>
         -version=<X.Y.Z> -files=<tar> [options]

  Pushes the version as one manifest, the same on every platform, whose
  layer is the tar given (the fragment's files; publish does not read
  them), signs it, and attaches the signature. A version that already
  exists is refused, unless it is this same content, in which case publish
  signs what is there.

  Signing works as for plugins: keyless in a GitHub Actions job with
  "id-token: write", or with -dev-key.

Options:
  -to=<location>                         ghcr.io (default), http://host:port,
                                         or oci-layout:///abs/dir.
  -address=<address>                     <namespace>/<host>/fragment/<name>.
  -version=<X.Y.Z>                       A leading v, as in a git tag, is
                                         dropped.
  -files=<path>                          The fragment's files, as a tar.
  -requires-fragment=<name>=<from>@<range>
                                         A fragment this one requires; repeat.
                                         A three-segment <from> is in this
                                         fragment's namespace.
  -requires-plugin=<address>=<range>     A plugin the project must require for
                                         this fragment to work; repeat.
  -dev-key=<path>                        Sign with this private key.
```

### index build

```text
Usage: plugin-registry index build -namespace=<ns> -catalog=<file> [options]

  Lists every published version of each catalog plugin, records its digest
  and platforms, merges the catalog's yanks and deprecations, and prints
  the index. A version whose digest differs from the current index's is
  refused: somebody re-pushed a published version.

  With -push it pushes the index to <registry>/<ns>/registry-index:latest
  and signs it: keyless in GitHub Actions, or with -dev-key.

Options:
  -namespace=<ns>       The namespace to index.
  -catalog=<file>       The catalog: descriptions, sources, yanks, deprecations.
  -registry=<location>  ghcr.io (default), http://host:port, or oci-layout:///dir.
  -push                 Push and sign instead of printing.
  -dev-key=<path>       Sign with this key, and trust it for the current index.
  -identity=<regexp>    The certificate identity the current index must be
                        signed by. Default: the index workflow of
                        <ns>/plugin-registry on main, as hosts expect. Set it
                        when another workflow builds the index, to the
                        identity that namespace's hosts trust.
```

Because the current index is read and verified first, a build against a layout that already holds a
dev-signed index needs `-dev-key` even without `-push`. A namespace whose index another repository's
workflow builds (its hosts set `Host.IndexTrust` to match) passes that workflow's identity as
`-identity`, or every build after the first fails to verify the index it replaces. This repository's `catalog.yaml` is the
catalog `.github/workflows/index.yml` builds `ghcr.io/blairham/registry-index` from.

### dev keygen

```text
Usage: plugin-registry dev keygen [-force]

  Writes an ECDSA P-256 key to $XDG_CONFIG_HOME/blairham/dev-key.pem (mode
  0600) and its public half beside it. Sign with publish -dev-key, and
  trust it in a host with "<host> dev trust <namespace> <public key>". Hosts
  trust it only for artifacts read from local layouts.

  -force  Replace an existing key.
```

## Host commands

`hostcmd.Commands` returns these for a host to mount. `<host>` is the host's name (`chaos-lab`), and
`<group>` is its name for plugins (`Options.Group`, `plugins` by default; the design's
examples use `providers`). Synopses and usage are from `hostcmd/hostcmd.go`.

| Command | Does |
|---|---|
| `<host> init [-locked]` | Pin, verify and fetch every required plugin. Resolves every requirement the lock does not pin yet, verifies its signature, fetches it for this machine, writes the lock, then names any pinned version since yanked. `-locked` changes nothing and fails if the lock does not already answer every requirement; it is the default when `CI` is set. With `Options.Fragments`, it pins the project's fragments too. |
| `<host> update [<address>...]` | Move pins (all, or the named ones) to the newest versions their constraints allow, verified. A version whose tag now names different content is refused, not followed. |
| `<host> <group> list` | Show required, locked, cached and overridden plugins. |
| `<host> <group> search [-namespace=<ns>] <text>` | Search the plugin index. |
| `<host> <group> path <address>` | Print the binary a plugin runs from, installing the pinned version first if the cache lacks it. |
| `<host> <group> mirror <dir>` | Write every pinned version, for every platform the lock covers, with its signatures and the plugin index, to an OCI layout at `<dir>`. Point a mirror at `oci-layout://<dir>` to resolve from it with no network. |
| `<host> cache prune` | Remove cached plugins no lock on this machine pins. |
| `<host> dev link [-host-only] <address> <path>` | Run a local build in place of a plugin. `<path>` is a binary, or a Go module directory built when its sources change. The lock is never touched; a frozen run (CI) refuses to start with an override set. The override goes in the shared dev file every host reads, or with `-host-only` in this host's own, which wins. |
| `<host> dev unlink <address>` | Stop overriding a plugin. |
| `<host> dev list` | List dev overrides and trusted dev keys. |
| `<host> dev trust [-host-only] <namespace> <public-key.pem>` | Trust signatures made with this key on plugins and indexes read from a local OCI layout, never from a registry. Every host trusts it, or with `-host-only` this host alone. |

## Files and directories

| Path | Holds |
|---|---|
| `$XDG_DATA_HOME/plugin-registry/plugins` | The shared plugin cache: blobs by digest, each plugin linked at `<namespace>/<type, hyphenated>/<name>/<version>/<name>-<kind>`. A host's older `$XDG_DATA_HOME/<host>/plugins/registry` is read, never written. |
| `$XDG_CONFIG_HOME/plugin-registry/dev.yaml` | The shared dev file: overrides and trusted dev keys, what `dev link` and `dev trust` write. |
| `$XDG_CONFIG_HOME/<host>/dev.yaml` | A host's own dev file (`-host-only`); wins over the shared one. |
| `$XDG_CONFIG_HOME/blairham/dev-key.pem`, `dev-key.pub.pem` | The dev signing key `dev keygen` writes. |
| The host's lock file | Pins: version, constraint, index digest, a digest per platform, and the signer. The host names it (`chaos-lab.lock`, `kind-compose.lock`). |
