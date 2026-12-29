// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/hashicorp/cli"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/hostcmd"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/trustroot"
)

type indexBuildCommand struct {
	ui  cli.Ui
	out io.Writer
}

func (c *indexBuildCommand) Synopsis() string { return "Build the plugin index from the registry" }

func (c *indexBuildCommand) Help() string {
	return `Usage: plugin-registry index build -namespace=<ns> -catalog=<file> [options]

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
`
}

type indexBuildOptions struct {
	Namespace string `long:"namespace"`
	Catalog   string `long:"catalog"`
	Registry  string `long:"registry"  default:"ghcr.io"`
	DevKey    string `long:"dev-key"`
	Identity  string `long:"identity"`
	Push      bool   `long:"push"`
}

// indexTrust is the policy the current index is verified against:
// host.IndexTrust, with -identity in place of its identity when given.
func indexTrust(o indexBuildOptions) (host.Trust, error) {
	t := host.IndexTrust(o.Namespace)
	if o.Identity == "" {
		return t, nil
	}
	if _, err := regexp.Compile(o.Identity); err != nil {
		return host.Trust{}, fmt.Errorf("-identity: %w", err)
	}
	t.Identity = o.Identity
	return t, nil
}

func (c *indexBuildCommand) Run(args []string) int {
	var o indexBuildOptions
	rest, err := hostcmd.ParseFlags(&o, args)
	if err == nil && (len(rest) != 0 || o.Namespace == "" || o.Catalog == "") {
		err = errors.New("-namespace and -catalog are required")
	}
	if err == nil {
		_, err = indexTrust(o)
	}
	if err != nil {
		c.ui.Error(err.Error() + "\n\n" + c.Help())
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = c.build(ctx, o); err != nil {
		c.ui.Error("index build: " + err.Error())
		return 1
	}
	return 0
}

func (c *indexBuildCommand) build(ctx context.Context, o indexBuildOptions) error {
	b, err := os.ReadFile(o.Catalog)
	if err != nil {
		return err
	}
	cat, err := index.ParseCatalog(b)
	if err != nil {
		return err
	}
	opts := source.Options{Token: os.Getenv("GITHUB_TOKEN")}
	dst, err := source.Open(ctx, o.Registry, index.Repository(o.Namespace), opts)
	if err != nil {
		return err
	}
	prev, err := c.previous(ctx, dst, o)
	if err != nil {
		return err
	}
	open := func(ctx context.Context, a address.Address) (source.Source, error) {
		return source.Open(ctx, o.Registry, a.Repository(), opts)
	}
	d, err := index.Build(ctx, o.Namespace, cat, open, prev, time.Now())
	if err != nil {
		return err
	}
	for _, s := range d.Skipped {
		// The ::warning:: form is an annotation in GitHub Actions and plain
		// text anywhere else.
		c.ui.Warn("::warning::not indexed: " + s)
	}
	if !o.Push {
		doc, merr := d.Marshal()
		if merr != nil {
			return merr
		}
		_, err = c.out.Write(doc)
		return err
	}
	signer, err := newSigner(ctx, o.DevKey)
	if err != nil {
		return err
	}
	m, err := index.Push(ctx, dst, d)
	if err != nil {
		return err
	}
	mb, err := content.FetchAll(ctx, dst, m)
	if err != nil {
		return err
	}
	bundle, err := signer.Sign(ctx, mb)
	if err != nil {
		return fmt.Errorf("the index is pushed but unsigned, so hosts will ignore it; rerun: %w", err)
	}
	if aerr := signature.Attach(ctx, dst, m, bundle); aerr != nil {
		return aerr
	}
	c.ui.Output(fmt.Sprintf("Pushed and signed %s/%s:%s %s (%d plugin(s)).",
		o.Registry, index.Repository(o.Namespace), index.Tag, m.Digest, len(d.Plugins)))
	return nil
}

// previous is the index being replaced, verified, or nil when there is none
// yet. An index that exists but does not verify stops the build: its digests
// are what a re-pushed version is checked against.
func (c *indexBuildCommand) previous(
	ctx context.Context,
	src source.Source,
	o indexBuildOptions,
) (*index.Document, error) {
	tr, err := trustroot.Default()
	if err != nil {
		return nil, err
	}
	trust, err := indexTrust(o)
	if err != nil {
		return nil, err
	}
	v := &signature.Verifier{Root: tr, Policies: []signature.Policy{signature.Policy(trust)}}
	if o.DevKey != "" {
		pub, perr := publicKeyFor(o.DevKey)
		if perr != nil {
			return nil, perr
		}
		v.Keys = []signature.Key{{Namespace: o.Namespace, PEM: pub}}
	}
	d, err := index.Fetch(ctx, src, func(ctx context.Context, src source.Source, d digest.Digest) error {
		_, verr := v.VerifyRef(ctx, src, o.Namespace, index.Ref, d)
		return verr
	})
	switch {
	case errors.Is(err, source.ErrNotFound):
		return nil, nil //nolint:nilnil // no index yet is not an error
	case errors.Is(err, source.ErrUnreadable):
		// GHCR says the same for "no such package" as for "not yours to
		// read"; the workflow's own token reads its own package, so here it
		// means there is no index yet.
		c.ui.Warn("::warning::no previous index to check digests against: " + err.Error())
		return nil, nil //nolint:nilnil // see above
	}
	return d, err
}
