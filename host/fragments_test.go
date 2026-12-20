// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/source"
)

const fragmentRepo = "acme/chaos-lab/fragment/kafka"

// publishFragment puts a dev-key-signed kafka fragment at the mirror, needing
// the fixture's provider at plugins.
func (f *fixture) publishFragment(t *testing.T, v, plugins string) {
	t.Helper()
	dst, err := source.Open(t.Context(), f.mirror, fragmentRepo, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := artifact.FragmentConfig{Name: "kafka", Version: v, Schema: artifact.FragmentSchema}
	if plugins != "" {
		cfg.Requires.Plugins = map[string]string{short: plugins}
	}
	d, err := artifact.PublishFragment(t.Context(), dst, cfg, []byte("kafka files "+v), nil)
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, dst, d)
}

var events = []host.FragmentUse{{Name: "events", From: "chaos-lab/fragment/kafka", Version: "^2"}}

func TestFragmentsPinVerifiedAndInstall(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "x")
	f.publishFragment(t, "2.0.0", "^0.7")
	if _, err := f.h.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}

	res, err := f.h.EnsureFragments(t.Context(), events)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Changes) != 1 || res.Changes[0].To != "2.0.0" {
		t.Fatalf("changes = %v", res.Changes)
	}
	l, _, err := lock.Read(f.h.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	e := l.Fragments["ghcr.io/"+fragmentRepo]
	// Verified with the dev key, as a plugin would be.
	if e.Version != "2.0.0" || e.RequiredBy["project#events"] != "^2" || e.Signer.Identity == "" {
		t.Fatalf("fragment entry = %+v", e)
	}
	// Writing the fragments kept the plugin pins.
	if _, ok := l.Plugins["ghcr.io/"+repo]; !ok {
		t.Fatalf("plugin pin lost: %+v", l.Plugins)
	}

	// Prune keeps what a fragment pin needs: with the mirror gone, the files
	// still come from the cache.
	if _, err = f.h.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(strings.TrimPrefix(f.mirror, source.LayoutScheme)); err != nil {
		t.Fatal(err)
	}
	got, err := f.h.Fragment(t.Context(), "chaos-lab/fragment/kafka")
	if err != nil {
		t.Fatalf("after prune, offline: %v", err)
	}
	if b, err := os.ReadFile(got.Files); err != nil || string(b) != "kafka files 2.0.0" {
		t.Fatalf("files = %q, %v", b, err)
	}
}

func TestFragmentsRefuseAnUntrustedSignature(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	dst, err := source.Open(t.Context(), f.mirror, fragmentRepo, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := artifact.FragmentConfig{Name: "kafka", Version: "2.0.0", Schema: artifact.FragmentSchema}
	if _, err = artifact.PublishFragment(t.Context(), dst, cfg, []byte("unsigned"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = f.h.EnsureFragments(t.Context(), events); err == nil || !strings.Contains(err.Error(), "verifying") {
		t.Fatalf("an unsigned fragment was pinned: %v", err)
	}
	if l, _, _ := lock.Read(f.h.LockPath); len(l.Fragments) != 0 {
		t.Fatalf("lock = %+v", l.Fragments)
	}
}

func TestFragmentsNameThePluginsTheyNeed(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "x")
	if _, err := f.h.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The project pins the provider at 0.7.0; the fragment needs 0.8.
	f.publishFragment(t, "2.0.0", "^0.8")
	_, err := f.h.EnsureFragments(t.Context(), events)
	if !errors.Is(err, host.ErrFragmentPlugins) ||
		!strings.Contains(err.Error(), "ghcr.io/"+repo+" is pinned at 0.7.0, and ghcr.io/"+fragmentRepo+" needs ^0.8") {
		t.Fatalf("err = %v", err)
	}

	// A project that does not require the provider at all is told to add it,
	// and the lock still gains no plugin.
	f.h.Requires = map[string]string{}
	_, err = f.h.EnsureFragments(t.Context(), events)
	if !errors.Is(err, host.ErrFragmentPlugins) || !strings.Contains(err.Error(), "add ghcr.io/"+repo+` "^0.8"`) {
		t.Fatalf("err = %v", err)
	}
}
