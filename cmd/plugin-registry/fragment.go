// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/hashicorp/cli"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/hostcmd"
	"github.com/blairham/plugin-registry/publish"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

type publishFragmentCommand struct{ ui cli.Ui }

// deprecation is what publish fragment prints before it publishes.
const deprecation = "Warning: publish fragment is deprecated. Fragments moved to " +
	"github.com/blairham/stack-fragments: publish with its `stack-fragments pack` instead. " +
	"This command still works, for repositories that have not moved yet."

func (c *publishFragmentCommand) Synopsis() string {
	return "Publish and sign one fragment version (deprecated)"
}

func (c *publishFragmentCommand) Help() string {
	return `Usage: plugin-registry publish fragment -address=<ns>/<host>/fragment/<name>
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
`
}

type publishFragmentOptions struct {
	To       string   `long:"to"                default:"ghcr.io"`
	Address  string   `long:"address"`
	Version  string   `long:"version"`
	Files    string   `long:"files"`
	DevKey   string   `long:"dev-key"`
	Requires []string `long:"requires-fragment"`
	Plugins  []string `long:"requires-plugin"`
}

func (c *publishFragmentCommand) Run(args []string) int {
	var o publishFragmentOptions
	rest, err := hostcmd.ParseFlags(&o, args)
	if err == nil && len(rest) != 0 {
		err = fmt.Errorf("unexpected arguments: %s", strings.Join(rest, " "))
	}
	if err == nil && (o.Address == "" || o.Version == "" || o.Files == "") {
		err = errors.New("-address, -version and -files are required")
	}
	if err != nil {
		c.ui.Error(err.Error() + "\n\n" + c.Help())
		return 1
	}
	c.ui.Warn(deprecation)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = c.publish(ctx, o); err != nil {
		c.ui.Error("publish fragment: " + err.Error())
		return 1
	}
	return 0
}

func (c *publishFragmentCommand) publish(ctx context.Context, o publishFragmentOptions) error {
	a, err := address.Parse(o.Address, address.Defaults{})
	if err != nil {
		return err
	}
	v, err := version.Parse(strings.TrimPrefix(o.Version, "v"))
	if err != nil {
		return err
	}
	req, err := fragmentRequires(o.Requires, o.Plugins)
	if err != nil {
		return err
	}
	files, err := os.ReadFile(o.Files)
	if err != nil {
		return err
	}
	signer, err := newSigner(ctx, o.DevKey)
	if err != nil {
		return err
	}
	dst, err := source.Open(ctx, o.To, a.Repository(), source.Options{Token: os.Getenv("GITHUB_TOKEN")})
	if err != nil {
		return err
	}
	//nolint:staticcheck // the deprecated command publishes through the deprecated call
	d, err := publish.Fragment(ctx, publish.FragmentOptions{
		Target: dst, Signer: signer, Address: a, Version: v, Requires: req, Files: files,
	})
	if err != nil {
		return err
	}
	c.ui.Output(fmt.Sprintf("Published %s/%s:%s %s, signed.", o.To, a.Repository(), v, d.Digest))
	return nil
}

// fragmentRequires reads -requires-fragment <name>=<from>@<range> and
// -requires-plugin <address>=<range>.
func fragmentRequires(fragments, plugins []string) (artifact.FragmentRequires, error) {
	var r artifact.FragmentRequires
	for _, s := range fragments {
		name, rest, ok := strings.Cut(s, "=")
		from, rng, ok2 := strings.Cut(rest, "@")
		if !ok || !ok2 || name == "" || from == "" || rng == "" {
			return r, fmt.Errorf("-requires-fragment %q: want <name>=<from>@<range>", s)
		}
		if r.Fragments == nil {
			r.Fragments = map[string]artifact.FragmentDependency{}
		}
		if _, dup := r.Fragments[name]; dup {
			return r, fmt.Errorf("-requires-fragment: %s given twice", name)
		}
		r.Fragments[name] = artifact.FragmentDependency{From: from, Version: rng}
	}
	for _, s := range plugins {
		a, rng, ok := strings.Cut(s, "=")
		if !ok || a == "" || rng == "" {
			return r, fmt.Errorf("-requires-plugin %q: want <address>=<range>", s)
		}
		if r.Plugins == nil {
			r.Plugins = map[string]string{}
		}
		r.Plugins[a] = rng
	}
	return r, nil
}
