// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package index_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote/errcode"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

var linux = artifact.Platform{OS: "linux", Architecture: "amd64"}

const catalogYAML = `plugins:
  chaos-lab/provider/kind-compose:
    description: Run chaos-lab scenarios against a kind-compose project
    source: https://github.com/acme/kind-compose-provider
    yanked:
      0.6.1: tears down the wrong namespace
    deprecated:
      0.6.0: use 0.7
  chaos-lab/provider/k3s:
    description: Run chaos-lab scenarios against k3s
    source: https://github.com/acme/k3s-provider
`

type registry struct{ dir string }

func (r registry) open(ctx context.Context, a address.Address) (source.Source, error) {
	return source.Open(ctx, source.LayoutScheme+r.dir, a.Repository(), source.Options{})
}

func (r registry) target(t *testing.T, repo string) source.Target {
	t.Helper()
	s, err := source.Open(t.Context(), source.LayoutScheme+r.dir, repo, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (r registry) publish(t *testing.T, name, v, body string) {
	t.Helper()
	_, err := artifact.Publish(t.Context(), r.target(t, "acme/chaos-lab/provider/"+name),
		artifact.Config{Host: "chaos-lab", Kind: "provider", Name: name, Version: v, Protocol: 1},
		[]artifact.Binary{{Platform: linux, Data: []byte(body)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

func build(t *testing.T, r registry, prev *index.Document) (*index.Document, error) {
	t.Helper()
	c, err := index.ParseCatalog([]byte(catalogYAML))
	if err != nil {
		t.Fatal(err)
	}
	return index.Build(t.Context(), "acme", c, r.open, prev, time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
}

func TestBuildPushFetch(t *testing.T) {
	r := registry{dir: t.TempDir()}
	for _, v := range []string{"0.6.0", "0.6.1", "0.7.0"} {
		r.publish(t, "kind-compose", v, v)
	}
	r.publish(t, "k3s", "0.1.0", "k3s")

	d, err := build(t, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	kc := d.Plugins["chaos-lab/provider/kind-compose"]
	if len(kc.Versions) != 3 || kc.Versions["0.6.1"].Yanked == "" || kc.Versions["0.6.0"].Deprecated != "use 0.7" {
		t.Fatalf("kind-compose entry = %+v", kc)
	}
	if got, _ := d.Latest("chaos-lab/provider/kind-compose"); got != "0.7.0" {
		t.Fatalf("Latest = %q", got)
	}
	if got := d.Search("K3S"); len(got) != 1 || got[0] != "chaos-lab/provider/k3s" {
		t.Fatalf("Search(K3S) = %v", got)
	}

	// Push it, sign it with a dev key, and read it back through verification.
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dst := r.target(t, index.Repository("acme"))
	m, err := index.Push(t.Context(), dst, d)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &signature.Verifier{Keys: []signature.Key{{Namespace: "acme", PEM: pub}}}
	verify := func(ctx context.Context, src source.Source, subject digest.Digest) error {
		_, verr := verifier.VerifyRef(ctx, src, "acme", index.Ref, subject)
		return verr
	}
	if _, err = index.Fetch(t.Context(), dst, verify); !errors.Is(err, signature.ErrUnsigned) {
		t.Fatalf("Fetch(unsigned) = %v; want ErrUnsigned", err)
	}
	kp, err := signature.LoadKeypair(priv)
	if err != nil {
		t.Fatal(err)
	}
	mb, err := content.FetchAll(t.Context(), dst, m)
	if err != nil {
		t.Fatal(err)
	}
	b, err := signature.SignBundle(t.Context(), kp, mb)
	if err != nil {
		t.Fatal(err)
	}
	if err = signature.Attach(t.Context(), dst, m, b); err != nil {
		t.Fatal(err)
	}
	got, err := index.Fetch(t.Context(), dst, verify)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "acme"})
	v, _ := version.Parse("0.6.1")
	if rel, ok := got.Release(a, v); !ok || rel.Yanked != "tears down the wrong namespace" || len(rel.Platforms) != 1 {
		t.Fatalf("fetched 0.6.1 = %+v, %v", rel, ok)
	}
}

func TestBuildRefusesAMovedVersion(t *testing.T) {
	r := registry{dir: t.TempDir()}
	r.publish(t, "kind-compose", "0.7.0", "original")
	r.publish(t, "k3s", "0.1.0", "k3s")
	prev, err := build(t, r, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Re-push 0.7.0 with other content by moving its tag in the layout.
	r.publish(t, "kind-compose", "0.7.1", "replacement")
	other := r.target(t, "acme/chaos-lab/provider/kind-compose")
	d, err := other.Resolve(t.Context(), "0.7.1")
	if err != nil {
		t.Fatal(err)
	}
	if err = other.Tag(t.Context(), d, "0.7.0"); err != nil {
		t.Fatal(err)
	}
	if _, err = build(t, r, prev); !errors.Is(err, index.ErrMovedTag) {
		t.Fatalf("Build after a re-push = %v; want ErrMovedTag", err)
	}
}

func TestParseCatalogRefusals(t *testing.T) {
	for name, y := range map[string]string{
		"unknown field":   "plugins:\n  chaos-lab/provider/x:\n    summary: not a catalog field\n",
		"bad key":         "plugins:\n  chaos-lab/x:\n    description: x\n",
		"bad version":     "plugins:\n  chaos-lab/provider/x:\n    yanked:\n      v1.0.0: why\n",
		"yank, no reason": "plugins:\n  chaos-lab/provider/x:\n    yanked:\n      1.0.0: \"\"\n",
	} {
		if _, err := index.ParseCatalog([]byte(y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCatalogTakesHostNeutralKeys(t *testing.T) {
	y := "plugins:\n  cluster/provider/k3s:\n    description: x\n  cloud/aws/service/s3:\n    description: y\n"
	c, err := index.ParseCatalog([]byte(y))
	if err != nil || len(c.Plugins) != 2 {
		t.Fatalf("ParseCatalog = %v, %v", c, err)
	}
	a, err := address.ParseQualified("acme/cloud/aws/service/s3")
	if err != nil || index.Key(a) != "cloud/aws/service/s3" {
		t.Fatalf("Key = %q, %v", index.Key(a), err)
	}
}

// denied is a source whose repository listing is refused, as GHCR refuses a
// package that is missing or private.
type denied struct{ source.Source }

func (denied) Tags(context.Context, string, func([]string) error) error {
	return &errcode.ErrorResponse{StatusCode: http.StatusForbidden}
}

func TestBuildSkipsUnreadablePlugins(t *testing.T) {
	r := registry{dir: t.TempDir()}
	r.publish(t, "kind-compose", "0.7.0", "kind-compose")
	r.publish(t, "k3s", "0.1.0", "k3s")
	prev, err := build(t, r, nil)
	if err != nil {
		t.Fatal(err)
	}

	// k3s becomes unreadable: the build goes on, keeps what prev knew of it,
	// and reports it.
	c, err := index.ParseCatalog([]byte(catalogYAML))
	if err != nil {
		t.Fatal(err)
	}
	open := func(ctx context.Context, a address.Address) (source.Source, error) {
		s, oerr := r.open(ctx, a)
		if a.Name == "k3s" {
			return denied{s}, oerr
		}
		return s, oerr
	}
	d, err := index.Build(t.Context(), "acme", c, open, prev, time.Now())
	if err != nil {
		t.Fatalf("Build with an unreadable plugin: %v", err)
	}
	if len(d.Skipped) != 1 || !strings.Contains(d.Skipped[0], "chaos-lab/provider/k3s") {
		t.Fatalf("Skipped = %q", d.Skipped)
	}
	if _, ok := d.Plugins["chaos-lab/provider/k3s"].Versions["0.1.0"]; !ok {
		t.Fatal("the previous index's k3s entry was dropped")
	}
	if len(d.Plugins["chaos-lab/provider/kind-compose"].Versions) != 1 {
		t.Fatal("the readable plugin was not indexed")
	}
	// With no previous index, the unreadable plugin is simply absent.
	if d, err = index.Build(t.Context(), "acme", c, open, nil, time.Now()); err != nil || len(d.Plugins) != 1 {
		t.Fatalf("Build with no previous index: %d plugins, %v", len(d.Plugins), err)
	}
}
