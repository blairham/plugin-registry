// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/registry"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
)

const (
	short = "chaos-lab/provider/kind-compose"
	repo  = "acme/chaos-lab/provider/kind-compose"
)

type fixture struct {
	h       *host.Host
	stderr  *bytes.Buffer
	mirror  string // the location the namespace is mirrored to
	private []byte
}

func no() *bool { f := false; return &f }

func newFixture(t *testing.T, mirror string) *fixture {
	t.Helper()
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{stderr: &bytes.Buffer{}, mirror: mirror, private: priv}
	f.h = &host.Host{
		Name:         "chaos-lab",
		Version:      "0.9.0",
		Namespace:    "acme",
		Requires:     map[string]string{short: "^0.7"},
		Mirrors:      map[string]string{"ghcr.io/acme": mirror},
		DevKeys:      []signature.Key{{Namespace: "acme", PEM: pub}},
		Protocols:    map[string]int{"provider": 2},
		LockPath:     filepath.Join(t.TempDir(), "chaos-lab.lock"),
		Cache:        cache.Cache{Dir: t.TempDir()},
		Stderr:       f.stderr,
		Frozen:       no(),
		DevOverrides: map[string]string{},
	}
	return f
}

// publish puts a signed plugin for this machine's platform at the mirror.
func (f *fixture) publish(t *testing.T, cfg artifact.Config, body string) {
	t.Helper()
	f.publishAt(t, repo, cfg, body)
}

// publishAt is publish, to another repository.
func (f *fixture) publishAt(t *testing.T, repo string, cfg artifact.Config, body string) {
	t.Helper()
	loc, o := f.mirror, source.Options{}
	dst, err := source.Open(t.Context(), loc, repo, o)
	if err != nil {
		t.Fatal(err)
	}
	d, err := artifact.Publish(
		t.Context(),
		dst,
		cfg,
		[]artifact.Binary{{Platform: host.Platform(), Data: []byte(body)}},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, dst, d)
}

// attach signs d with the dev key and attaches the bundle.
func (f *fixture) attach(t *testing.T, dst source.Target, d ocispec.Descriptor) {
	t.Helper()
	kp, err := signature.LoadKeypair(f.private)
	if err != nil {
		t.Fatal(err)
	}
	b, err := content.FetchAll(t.Context(), dst, d)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := signature.SignBundle(t.Context(), kp, b)
	if err != nil {
		t.Fatal(err)
	}
	if err = signature.Attach(t.Context(), dst, d, bundle); err != nil {
		t.Fatal(err)
	}
}

func provider(protocol int) artifact.Config {
	return artifact.Config{Host: "chaos-lab", Kind: "provider", Name: "kind-compose", Version: "0.7.0", Protocol: protocol}
}

func layoutMirror(t *testing.T) string {
	t.Helper()
	return source.LayoutScheme + t.TempDir()
}

func TestPluginResolvesLocksAndInstalls(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "#!/bin/sh\necho kind-compose-provider\n")

	p, err := f.h.Plugin(t.Context(), short)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "#!/bin/sh\necho kind-compose-provider\n" {
		t.Fatalf("binary = %q", b)
	}
	// It runs from a path that names it, not from the content store.
	want := filepath.Join(f.h.Cache.Dir, "acme", "chaos-lab-provider", "kind-compose", "0.7.0", "kind-compose-provider")
	if p != want {
		t.Fatalf("Plugin = %s, want %s", p, want)
	}
	l, ok, err := lock.Read(f.h.LockPath)
	if err != nil || !ok {
		t.Fatalf("lock not written: %v %v", ok, err)
	}
	e := l.Plugins["ghcr.io/"+repo]
	if e.Version != "0.7.0" || e.Signer.Issuer != signature.KeyIssuer {
		t.Fatalf("lock entry = %+v", e)
	}
	if !strings.Contains(f.stderr.String(), "locked ghcr.io/"+repo+" 0.7.0") {
		t.Fatalf("no notice of the new pin: %q", f.stderr)
	}

	// Frozen, with the lock in place: still runs, and pins nothing new.
	frozen := true
	f.h.Frozen = &frozen
	if _, err = f.h.Plugin(t.Context(), short); err != nil {
		t.Fatalf("frozen run with a complete lock: %v", err)
	}
}

func TestFrozenWithoutALockFails(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "x")
	t.Setenv("CI", "true")
	f.h.Frozen = nil // decided by CI
	if _, err := f.h.Plugin(t.Context(), short); !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("Plugin in CI with no lock = %v; want ErrFrozen", err)
	}
	if _, err := os.Stat(f.h.LockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a frozen run wrote the lock: %v", err)
	}
}

func TestDevKeyIsNotTrustedFromARegistry(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	f := newFixture(t, "http://"+strings.TrimPrefix(srv.URL, "http://"))
	f.publish(t, provider(2), "x")
	// Signed with the dev key, but read from a registry: refused.
	if _, err := f.h.Plugin(t.Context(), short); !errors.Is(err, signature.ErrUntrusted) {
		t.Fatalf("Plugin(dev-signed, from a registry) = %v; want ErrUntrusted", err)
	}
}

func TestNotRequired(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	if _, err := f.h.Plugin(t.Context(), "chaos-lab/provider/k3s"); !errors.Is(err, host.ErrNotRequired) {
		t.Fatalf("Plugin(unrequired) = %v; want ErrNotRequired", err)
	}
}

func TestIncompatible(t *testing.T) {
	tests := map[string]artifact.Config{
		"protocol too old": provider(0),
		"protocol too new": provider(3),
		"needs newer host": func() artifact.Config { c := provider(2); c.MinHostVersion = "1.0.0"; return c }(),
		"another host":     func() artifact.Config { c := provider(2); c.Host = "kind-compose"; return c }(),
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, layoutMirror(t))
			f.publish(t, cfg, "x")
			if _, err := f.h.Plugin(t.Context(), short); !errors.Is(err, host.ErrIncompatible) {
				t.Fatalf("Plugin = %v; want ErrIncompatible", err)
			}
		})
	}
	// The previous protocol is still accepted, and a dev build ignores the minimum.
	f := newFixture(t, layoutMirror(t))
	c := provider(1)
	c.MinHostVersion = "9.0.0"
	f.publish(t, c, "x")
	f.h.Version = "dev"
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatalf("protocol N-1 on a dev build: %v", err)
	}
}

func TestDevOverrideBinary(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	bin := filepath.Join(t.TempDir(), "kind-compose-provider")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	f.h.DevOverrides[short] = bin
	p, err := f.h.Plugin(t.Context(), short)
	if err != nil || p != bin {
		t.Fatalf("Plugin = %q, %v; want the override", p, err)
	}
	if !strings.Contains(f.stderr.String(), "DEV OVERRIDE") {
		t.Fatalf("the override was not announced: %q", f.stderr)
	}
	if _, err = os.Stat(f.h.LockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an override wrote the lock")
	}
	frozen := true
	f.h.Frozen = &frozen
	if _, err = f.h.Plugin(t.Context(), short); !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("override in a frozen run = %v; want ErrFrozen", err)
	}
}

func TestDevOverrideBuildsAGoModule(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}
	f := newFixture(t, layoutMirror(t))
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil { //nolint:gosec // fixture
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.dev/plugin\n\ngo 1.22\n")
	write("main.go", "package main\n\nfunc main() { println(\"one\") }\n")
	f.h.DevOverrides[short] = dir

	first, err := f.h.Plugin(t.Context(), short)
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := exec.Command(first).
		CombinedOutput(); !strings.Contains(
		string(out),
		"one",
	) { //nolint:gosec // the built fixture
		t.Fatalf("built binary printed %q", out)
	}
	builds := strings.Count(f.stderr.String(), "building")
	if again, _ := f.h.Plugin(
		t.Context(),
		short,
	); again != first ||
		strings.Count(f.stderr.String(), "building") != builds {
		t.Fatal("an unchanged module was rebuilt")
	}
	write("main.go", "package main\n\nfunc main() { println(\"two\") }\n")
	second, err := f.h.Plugin(t.Context(), short)
	if err != nil || second == first {
		t.Fatalf("an edited module was not rebuilt: %q, %v", second, err)
	}
	if out, _ := exec.Command(second).
		CombinedOutput(); !strings.Contains(
		string(out),
		"two",
	) { //nolint:gosec // the built fixture
		t.Fatalf("rebuilt binary printed %q", out)
	}
}

// TestIndexYanksAndWarns publishes a dev-signed index to the mirror: a yanked
// version is skipped by resolution, and a lock that already pins it hears
// about it.
func TestIndexYanksAndWarns(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "0.7.0")
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.stderr.String(), "plugin index for acme unavailable") {
		t.Fatalf("a missing index was not reported: %q", f.stderr)
	}

	// Now index it, yanking 0.7.0.
	dir := strings.TrimPrefix(f.mirror, source.LayoutScheme)
	c, err := index.ParseCatalog(
		[]byte(
			"plugins:\n  chaos-lab/provider/kind-compose:\n    description: x\n    source: x\n    yanked:\n      0.7.0: broken\n",
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	open := func(ctx context.Context, a address.Address) (source.Source, error) {
		return source.Open(ctx, f.mirror, a.Repository(), source.Options{})
	}
	doc, err := index.Build(t.Context(), "acme", c, open, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dst, err := source.Open(t.Context(), source.LayoutScheme+dir, index.Repository("acme"), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := index.Push(t.Context(), dst, doc)
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, dst, m)

	warn, err := f.h.YankedPins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(warn) != 1 || !strings.Contains(warn[0], "0.7.0 is yanked: broken") {
		t.Fatalf("YankedPins = %q", warn)
	}

	// A fresh project cannot resolve the yanked version.
	f.h.LockPath = filepath.Join(t.TempDir(), "chaos-lab.lock")
	if _, err = f.h.Plugin(t.Context(), short); err == nil || !strings.Contains(err.Error(), "yanked: broken") {
		t.Fatalf("Plugin with only a yanked version = %v", err)
	}
}
