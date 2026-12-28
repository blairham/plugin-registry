# Getting started

This walks the publisher's path end to end on one machine, with nothing pushed anywhere: make a
dev signing key, publish a plugin to an OCI layout on disk, build and sign the plugin index, then
resolve and verify the plugin the way a host does. It is the design's
[testing the publish path without publishing](design.md#testing-the-publish-path-without-publishing),
and `cmd/plugin-registry`'s `TestTheDeveloperFlow` runs the same steps as a test.

Everything below was run with `plugin-registry` v0.6.1 and Go 1.27.5 on darwin/arm64. The output is
pasted as it came, with the scratch directory shown as `$DIR`; digests and the `generated` time
will differ on your machine wherever a key or a clock goes in.

## What you need

- Go 1.27.5 or later (the module's `go` directive).
- No registry account, no network beyond `go install`, and no Docker: an OCI layout is a directory.

## 1. Install the CLI, in a scratch directory

```sh
mkdir quickstart && cd quickstart
go install github.com/blairham/plugin-registry/cmd/plugin-registry@latest
export XDG_CONFIG_HOME=$PWD/config XDG_DATA_HOME=$PWD/data
```

The two `XDG_*` variables keep this walkthrough's dev key and cache out of your real ones. Leave `CI`
unset: a host is frozen when `CI` is set, and step 4 resolves a fresh lock.

## 2. Make a dev signing key

```sh
plugin-registry dev keygen
```

```text
Wrote $DIR/config/blairham/dev-key.pem and $DIR/config/blairham/dev-key.pub.pem.
Trust it with: <host> dev trust <namespace> $DIR/config/blairham/dev-key.pub.pem
```

The private key is mode 0600. A second `dev keygen` refuses to overwrite it without `-force`. A
host trusts this key only for artifacts read from a local layout, never from a registry.

## 3. Publish a plugin and the index to a layout

Any file stands in for the plugin binary:

```sh
printf '#!/bin/sh\necho hello from the plugin\n' > hello-provider
plugin-registry publish -to=oci-layout://$PWD/registry \
  -address=acme/chaos-lab/provider/hello -version=v0.1.0 -protocol=1 \
  -binary=$(go env GOOS)/$(go env GOARCH)=hello-provider \
  -dev-key=$XDG_CONFIG_HOME/blairham/dev-key.pem
```

```text
Published oci-layout://$DIR/registry/acme/chaos-lab/provider/hello:0.1.0 sha256:331b77a11686e1d7f736a31158719b83d8339ba7d490cdd021b7b898c4f3be3f (1 platform(s)), signed.
```

Without `-dev-key`, outside a GitHub Actions job with `id-token: write`, publish fails: it signs
keyless with the workflow's identity, or not at all.

Publishing the same binaries again succeeds (it signs what is there, which is how a release whose
signing step failed is finished). Publishing different binaries as the same version is refused:

```text
publish: version already published: ghcr.io/acme/chaos-lab/provider/hello 0.1.0 is sha256:331b77a11686e1d7f736a31158719b83d8339ba7d490cdd021b7b898c4f3be3f; these binaries make sha256:870547f3b4901987bfc66f8e3c2fe406785adada452a7d5fce158b9376ca417e, and a version is never replaced
```

Then the index. The catalog is the hand-kept half (descriptions, sources, yanks, deprecations);
`index build` adds every published version's digest and platforms. Without `-push` it prints the
index; with `-push` it pushes and signs it:

```sh
cat > catalog.yaml <<'EOF'
plugins:
  chaos-lab/provider/hello:
    description: A quick-start plugin
    source: https://github.com/acme/hello-provider
EOF
plugin-registry index build -namespace=acme -catalog=catalog.yaml \
  -registry=oci-layout://$PWD/registry
plugin-registry index build -namespace=acme -catalog=catalog.yaml \
  -registry=oci-layout://$PWD/registry -push -dev-key=$XDG_CONFIG_HOME/blairham/dev-key.pem
```

```text
{
  "generated": "2026-12-28T13:33:09.7381Z",
  "plugins": {
    "chaos-lab/provider/hello": {
      "versions": {
        "0.1.0": {
          "digest": "sha256:331b77a11686e1d7f736a31158719b83d8339ba7d490cdd021b7b898c4f3be3f",
          "platforms": [
            "darwin/arm64"
          ]
        }
      },
      "description": "A quick-start plugin",
      "source": "https://github.com/acme/hello-provider"
    }
  }
}
Pushed and signed oci-layout://$DIR/registry/acme/registry-index:latest sha256:58a793a0efff454c10bde9509608bcb30ac3de279155c5e06a548996543c650f (1 plugin(s)).
```

Once an index is pushed, every later build reads and verifies it first (that is how a re-pushed
version is caught), so it needs `-dev-key` even just to print. Without it:

```text
index build: index signature: no trusted signature: failed to verify log inclusion: not enough verified log entries from transparency log: 0 < 1
```

## 4. Resolve and verify it as a host

There is no `verify` command: verification is what a host does when it resolves a plugin. A host
is a program that embeds the `host` package, so this step is a small one. It mirrors
`ghcr.io/acme` to the layout, trusts the dev key, requires the plugin, and asks for it:

```sh
mkdir verify && cd verify
go mod init example.dev/verify
go get github.com/blairham/plugin-registry@latest
```

`main.go`:

```go
// Command verify resolves the quick-start plugin the way a host does: it
// reads the signed index, checks the plugin's signature against the dev key
// and its blobs against their digests, pins it in a lock, and prints the
// verified binary's path in the cache.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/signature"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: verify <layout dir> <dev public key>")
		os.Exit(2)
	}
	layout, pubPath := os.Args[1], os.Args[2]
	pub, err := os.ReadFile(pubPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	h := &host.Host{
		Name: "chaos-lab", Version: "0.9.0", Namespace: "acme",
		Requires: map[string]string{"chaos-lab/provider/hello": "^0.1"},
		// Read ghcr.io/acme from the layout publish wrote: nothing is fetched.
		Mirrors: map[string]string{"ghcr.io/acme": "oci-layout://" + layout},
		// A dev key is trusted only for artifacts read from a local layout.
		DevKeys:  []signature.Key{{Namespace: "acme", PEM: pub}},
		LockPath: "chaos-lab.lock",
		Cache:    cache.Cache{Dir: "cache"},
	}
	ctx := context.Background()
	bin, err := h.Plugin(ctx, "chaos-lab/provider/hello")
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		os.Exit(1)
	}
	fmt.Println("verified binary:", bin)
	idx, err := h.Index(ctx, "acme")
	if err != nil {
		fmt.Fprintln(os.Stderr, "index:", err)
		os.Exit(1)
	}
	fmt.Println("index search hello:", idx.Search("hello"))
}
```

```sh
go run . $XDG_CONFIG_HOME/../registry $XDG_CONFIG_HOME/blairham/dev-key.pub.pem
./cache/acme/chaos-lab-provider/hello/0.1.0/hello-provider
cat chaos-lab.lock
```

```text
chaos-lab: locked ghcr.io/acme/chaos-lab/provider/hello 0.1.0
verified binary: cache/acme/chaos-lab-provider/hello/0.1.0/hello-provider
index search hello: [chaos-lab/provider/hello]
hello from the plugin
plugins:
  ghcr.io/acme/chaos-lab/provider/hello:
    version: 0.1.0
    constraint: ^0.1
    digest: sha256:331b77a11686e1d7f736a31158719b83d8339ba7d490cdd021b7b898c4f3be3f
    platforms:
      darwin/arm64: sha256:97d3e0e3dfdfb3acaef7a9096e63bf09dd5d495bd5831f4f86aaa7ac5d01c671
    signer:
      issuer: key
      identity: sha256:dc20d5540b2ef06532c8ff5cbb965bd518fb62a2aee0725466948e0cf27c0082
platforms:
  - darwin/arm64
version: 1
```

The lock pins the index digest, each platform's binary digest and who signed it (here, the dev
key's fingerprint). Run it again and the plugin comes from the lock, with no `locked` notice. A real
host (chaos-lab, kind-compose) does the same through `init`, with the mirror and the trusted key in
its config and dev file (`<host> dev trust`).

## 5. What an untrusted key looks like

Make a second key and hand the host that one instead, with the lock and cache removed so it
resolves afresh:

```sh
XDG_CONFIG_HOME=$PWD/../other plugin-registry dev keygen
rm -rf chaos-lab.lock cache
go run . $XDG_CONFIG_HOME/../registry $PWD/../other/blairham/dev-key.pub.pem
```

```text
chaos-lab: plugin index for acme unavailable (index signature: no trusted signature: failed to verify log inclusion: not enough verified log entries from transparency log: 0 < 1; failed to verify signature: could not verify message: invalid signature when validating ASN.1 encoded signature); resolving without it
verify: ghcr.io/acme/chaos-lab/provider/hello: verifying 0.1.0: ghcr.io/acme/chaos-lab/provider/hello 0.1.0: no trusted signature: failed to verify log inclusion: not enough verified log entries from transparency log: 0 < 1; failed to verify signature: could not verify message: invalid signature when validating ASN.1 encoded signature; failed to verify log inclusion: not enough verified log entries from transparency log: 0 < 1; failed to verify signature: could not verify message: invalid signature when validating ASN.1 encoded signature
exit status 1
```

The index is advisory, so an untrusted one is skipped with a notice; the plugin itself is refused.
Nothing is cached and `chaos-lab.lock` is not written.

## Next

- [reference/cli.md](reference/cli.md): every command and flag.
- [design.md](design.md): resolution, the lock, trust and tag safety, mirrors and fragments.
- For a release, the plugin's own `publish-plugin.yml` runs `plugin-registry publish` with no
  `-dev-key`, so it signs keyless; see the README's [How it runs](../README.md#how-it-runs).
