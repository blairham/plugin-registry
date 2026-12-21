// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package resolve_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/resolve"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

var (
	linux = artifact.Platform{OS: "linux", Architecture: "amd64"}
	mac   = artifact.Platform{OS: "darwin", Architecture: "arm64"}
)

// fakeVerifier accepts everything unless refuse is set, and signs as identity.
type fakeVerifier struct {
	identity string
	refuse   bool
	// tagged signs each version from its own tag, as a release workflow
	// does: the identity gets @refs/tags/v<version>.
	tagged bool
}

func (f *fakeVerifier) Verify(
	_ context.Context,
	_ source.Source,
	_ address.Address,
	v version.Version,
	_ digest.Digest,
) (lock.Signer, error) {
	if f.refuse {
		return lock.Signer{}, errors.New("signature does not verify")
	}
	id := f.identity
	if f.tagged {
		id += "@refs/tags/v" + v.String()
	}
	return lock.Signer{Issuer: "https://issuer.example.dev", Identity: id}, nil
}

type fixture struct {
	src      source.Target
	addr     address.Address
	verifier *fakeVerifier
	r        *resolve.Resolver
	dir      string
	opens    int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{dir: t.TempDir(), verifier: &fakeVerifier{identity: "release.yml@refs/tags/v"}}
	a, err := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	f.addr = a
	f.src, err = source.Open(t.Context(), source.LayoutScheme+f.dir, a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.r = &resolve.Resolver{
		Open: func(ctx context.Context, a address.Address) (source.Source, error) {
			f.opens++
			return source.Open(ctx, source.LayoutScheme+f.dir, a.Repository(), source.Options{})
		},
		Verifier: f.verifier,
		Cache:    cache.Cache{Dir: t.TempDir()},
	}
	return f
}

func (f *fixture) publish(t *testing.T, v string, platforms ...artifact.Platform) ocispec.Descriptor {
	t.Helper()
	bins := make([]artifact.Binary, 0, len(platforms))
	for _, p := range platforms {
		bins = append(bins, artifact.Binary{Platform: p, Data: []byte("#!/bin/sh\necho " + p.String() + " " + v + "\n")})
	}
	d, err := artifact.Publish(t.Context(), f.src, artifact.Config{
		Host: "chaos-lab", Kind: "provider", Name: "kind-compose", Version: v, Protocol: 1,
	}, bins, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *fixture) req(t *testing.T, c string) []resolve.Requirement {
	t.Helper()
	vc, err := version.ParseConstraint(c)
	if err != nil {
		t.Fatal(err)
	}
	return []resolve.Requirement{{Address: f.addr, Constraint: vc}}
}

func TestEnsurePinsEveryPlatform(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux, mac)
	l := lock.New(linux.String(), mac.String())

	changes, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].To != "0.7.0" || changes[0].From != "" {
		t.Fatalf("changes = %v", changes)
	}
	e := l.Plugins[f.addr.String()]
	if len(e.Platforms) != 2 || e.Signer.Identity != f.verifier.identity {
		t.Fatalf("entry = %+v", e)
	}
	if err = l.Validate(); err != nil {
		t.Fatalf("resolver wrote an invalid lock: %v", err)
	}

	// A second Ensure finds everything pinned and touches no source.
	f.opens = 0
	changes, err = f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false)
	if err != nil || len(changes) != 0 || f.opens != 0 {
		t.Fatalf("second Ensure = %v, %v, opened %d sources", changes, err, f.opens)
	}
}

func TestEnsureNeverLocksAVersionMissingAPlatform(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux, mac)
	f.publish(t, "0.7.1", linux) // no mac build
	l := lock.New(linux.String(), mac.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
	if got := l.Plugins[f.addr.String()].Version; got != "0.7.0" {
		t.Fatalf("pinned %s; want 0.7.0, the highest with every platform", got)
	}
	// With only linux to cover, 0.7.1 is fine.
	l2 := lock.New(linux.String())
	if _, err := f.r.Ensure(t.Context(), l2, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
	if got := l2.Plugins[f.addr.String()].Version; got != "0.7.1" {
		t.Fatalf("linux-only lock pinned %s; want 0.7.1", got)
	}
}

func TestFrozenChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux)
	l := lock.New(linux.String())
	_, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), true)
	if !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("frozen Ensure on an empty lock = %v; want ErrFrozen", err)
	}
	if len(l.Plugins) != 0 || f.opens != 0 {
		t.Fatalf("frozen Ensure pinned %d, opened %d sources", len(l.Plugins), f.opens)
	}
	// Pinned, then the config's constraint changes: frozen refuses that too.
	if _, err = f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
	if _, err = f.r.Ensure(t.Context(), l, f.req(t, "0.7.0"), true); !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("frozen Ensure with a changed constraint = %v; want ErrFrozen", err)
	}
}

func TestUpdateMovesWithinTheConstraint(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux)
	l := lock.New(linux.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
	f.publish(t, "0.7.1", linux)
	f.publish(t, "0.8.0", linux) // outside ^0.7
	f.verifier.identity = "someone-else.yml@refs/tags/v"

	changes, err := f.r.Update(t.Context(), l, f.req(t, "^0.7"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].From != "0.7.0" || changes[0].To != "0.7.1" || !changes[0].SignerChanged {
		t.Fatalf("changes = %v; want 0.7.0 -> 0.7.1 with a signer change", changes)
	}
}

func TestUpdateRefusesAMovedTag(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux)
	other := f.publish(t, "0.7.5", linux)
	l := lock.New(linux.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "0.7.0"), false); err != nil {
		t.Fatal(err)
	}
	pinned := l.Plugins[f.addr.String()].Digest

	// Re-point the 0.7.0 tag at different content, as a registry allows.
	if err := f.src.Tag(t.Context(), other, "0.7.0"); err != nil {
		t.Fatal(err)
	}
	_, err := f.r.Update(t.Context(), l, f.req(t, "0.7.0"), nil)
	if !errors.Is(err, resolve.ErrTagMoved) {
		t.Fatalf("Update after the tag moved = %v; want ErrTagMoved", err)
	}
	if l.Plugins[f.addr.String()].Digest != pinned {
		t.Fatal("the pin changed after a refused update")
	}
}

func TestVerificationIsMandatory(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux)
	f.verifier.refuse = true
	l := lock.New(linux.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err == nil || len(l.Plugins) != 0 {
		t.Fatalf("an unverified version was pinned: %v, %v", err, l.Plugins)
	}
	f.r.Verifier = nil
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); !errors.Is(err, resolve.ErrNoVerifier) {
		t.Fatalf("Ensure with no verifier = %v; want ErrNoVerifier", err)
	}
}

func TestInstallOfflineAfterFirstUse(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux, mac)
	l := lock.New(linux.String(), mac.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Install(t.Context(), l, f.addr, mac); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	f.opens = 0
	got, err := f.r.Install(t.Context(), l, f.addr, mac)
	if err != nil || f.opens != 0 {
		t.Fatalf("offline Install = %v, opened %d sources", err, f.opens)
	}
	if b, _ := os.ReadFile(got.Path); string(b) != "#!/bin/sh\necho darwin/arm64 0.7.0\n" {
		t.Fatalf("binary = %q", b)
	}
	other, _ := address.Parse("chaos-lab/provider/k3s", address.Defaults{Namespace: "acme"})
	if _, err := f.r.Install(t.Context(), l, other, mac); !errors.Is(err, resolve.ErrNotLocked) {
		t.Fatalf("Install(unlocked) = %v; want ErrNotLocked", err)
	}
}

// A new version from the same workflow is signed from its own tag, which is
// no signer change (#21); the same upgrade from another workflow is.
func TestUpdateWithinOneWorkflowKeepsTheSigner(t *testing.T) {
	for _, tc := range []struct {
		next string
		want bool
	}{
		{"https://github.com/acme/p/.github/workflows/publish-plugin.yml", false},
		{"https://github.com/acme/p/.github/workflows/other.yml", true},
		{"https://github.com/evil/p/.github/workflows/publish-plugin.yml", true},
	} {
		f := newFixture(t)
		f.verifier.identity, f.verifier.tagged = "https://github.com/acme/p/.github/workflows/publish-plugin.yml", true
		f.publish(t, "0.7.0", linux)
		l := lock.New(linux.String())
		if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
			t.Fatal(err)
		}
		f.publish(t, "0.7.1", linux)
		f.verifier.identity = tc.next
		changes, err := f.r.Update(t.Context(), l, f.req(t, "^0.7"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(changes) != 1 || changes[0].SignerChanged != tc.want {
			t.Errorf("%s: changes = %v; want a signer change %v", tc.next, changes, tc.want)
		}
		if got := l.Plugins[changes[0].Address].Signer.Identity; !strings.HasSuffix(got, "@refs/tags/v0.7.1") {
			t.Errorf("the lock records %q, not the new version's signer", got)
		}
	}
}
