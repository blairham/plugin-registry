// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/hashicorp/cli"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/hostcmd"
	"github.com/blairham/plugin-registry/publish"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/trustroot"
	"github.com/blairham/plugin-registry/version"
)

type publishCommand struct{ ui cli.Ui }

func (c *publishCommand) Synopsis() string { return "Publish and sign one plugin version" }

func (c *publishCommand) Help() string {
	return `Usage: plugin-registry publish -address=<ns>/<type>/<name> -version=<X.Y.Z>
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
`
}

type publishOptions struct {
	To             string   `long:"to"               default:"ghcr.io"`
	Address        string   `long:"address"`
	Version        string   `long:"version"`
	MinHostVersion string   `long:"min-host-version"`
	Family         string   `long:"family"`
	DevKey         string   `long:"dev-key"`
	Binaries       []string `long:"binary"`
	Requires       []string `long:"requires"`
	Protocol       int      `long:"protocol"`
}

func (c *publishCommand) Run(args []string) int {
	var o publishOptions
	rest, err := hostcmd.ParseFlags(&o, args)
	if err == nil && len(rest) != 0 {
		err = fmt.Errorf("unexpected arguments: %s", strings.Join(rest, " "))
	}
	if err == nil && (o.Address == "" || o.Version == "" || o.Protocol == 0 || len(o.Binaries) == 0) {
		err = errors.New("-address, -version, -protocol and at least one -binary are required")
	}
	if err != nil {
		c.ui.Error(err.Error() + "\n\n" + c.Help())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = c.publish(ctx, o); err != nil {
		c.ui.Error("publish: " + err.Error())
		return 1
	}
	return 0
}

func (c *publishCommand) publish(ctx context.Context, o publishOptions) error {
	a, err := address.ParseQualified(o.Address)
	if err != nil {
		return err
	}
	v, err := version.Parse(strings.TrimPrefix(o.Version, "v"))
	if err != nil {
		return err
	}
	bins, err := readBinaries(o.Binaries)
	if err != nil {
		return err
	}
	requires := map[string]string{}
	for _, r := range o.Requires {
		k, val, ok := strings.Cut(r, "=")
		if !ok || k == "" || val == "" {
			return fmt.Errorf("-requires %q: want <name>=<range>", r)
		}
		requires[k] = val
	}
	signer, err := newSigner(ctx, o.DevKey)
	if err != nil {
		return err
	}
	dst, err := source.Open(ctx, o.To, a.Repository(), source.Options{Token: os.Getenv("GITHUB_TOKEN")})
	if err != nil {
		return err
	}
	d, err := publish.Publish(ctx, publish.Options{
		Target: dst, Signer: signer, Address: a, Version: v, Protocol: o.Protocol, Family: o.Family,
		MinHostVersion: o.MinHostVersion, Requires: requires, Binaries: bins,
	})
	if err != nil {
		return err
	}
	c.ui.Output(
		fmt.Sprintf("Published %s/%s:%s %s (%d platform(s)), signed.", o.To, a.Repository(), v, d.Digest, len(bins)),
	)
	return nil
}

func readBinaries(specs []string) ([]artifact.Binary, error) {
	out := make([]artifact.Binary, 0, len(specs))
	seen := map[string]bool{}
	for _, s := range specs {
		plat, path, ok := strings.Cut(s, "=")
		if !ok || path == "" {
			return nil, fmt.Errorf("-binary %q: want <os>/<arch>=<path>", s)
		}
		p, err := artifact.ParsePlatform(plat)
		if err != nil {
			return nil, err
		}
		if seen[p.String()] {
			return nil, fmt.Errorf("-binary: %s given twice", p)
		}
		seen[p.String()] = true
		b, err := os.ReadFile(path) //nolint:gosec // the binary the release built
		if err != nil {
			return nil, err
		}
		out = append(out, artifact.Binary{Platform: p, Data: b})
	}
	return out, nil
}

// newSigner returns the dev-key signer when a key is given, else a keyless
// signer with the GitHub Actions identity.
func newSigner(ctx context.Context, devKey string) (signature.Signer, error) {
	if devKey != "" {
		b, err := os.ReadFile(devKey) //nolint:gosec // the key the user named
		if err != nil {
			return nil, err
		}
		kp, err := signature.LoadKeypair(b)
		if err != nil {
			return nil, err
		}
		return signature.KeySigner{Keypair: kp}, nil
	}
	tok, err := signature.GitHubActionsIDToken(ctx, http.DefaultClient)
	if err != nil {
		return nil, fmt.Errorf("%w (or pass -dev-key to sign locally)", err)
	}
	tr, err := trustroot.Default()
	if err != nil {
		return nil, err
	}
	return &signature.Keyless{IDToken: tok, Root: tr}, nil
}
