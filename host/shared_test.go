// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/source"
)

// By default every host uses the shared directory, and a plugin a host
// fetched into its own older directory runs from there without a download.
func TestDefaultCacheIsSharedAndReadsLegacy(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)

	// chaos-lab, before the shared directory: its own directory.
	f := newFixture(t, layoutMirror(t))
	legacy, err := cache.DefaultDir("chaos-lab")
	if err != nil {
		t.Fatal(err)
	}
	f.h.Cache = cache.Cache{Dir: legacy}
	f.publish(t, provider(2), "binary")
	if _, err = f.h.Plugin(t.Context(), short); err != nil {
		t.Fatal(err)
	}

	// Now with the default: the registry is gone, and the plugin still runs.
	if err = os.RemoveAll(strings.TrimPrefix(f.mirror, source.LayoutScheme)); err != nil {
		t.Fatal(err)
	}
	f.h.Cache = cache.Cache{}
	p, err := f.h.Plugin(t.Context(), short)
	if err != nil {
		t.Fatalf("from the legacy directory, offline: %v", err)
	}
	shared := filepath.Join(data, "plugin-registry", "plugins")
	if !strings.HasPrefix(p, shared+string(filepath.Separator)) {
		t.Fatalf("Plugin = %s; want it under %s", p, shared)
	}
}

// Two hosts that speak a family run one copy of its plugin, each pinned in
// its own lock.
func TestTwoHostsShareOneCopy(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := neutralFixture(t)
	a.h.Cache = cache.Cache{}
	a.publishAt(t, neutralRepo, k3s("cluster-provider", 2), "k3s")
	pa, err := a.h.Plugin(t.Context(), neutral)
	if err != nil {
		t.Fatal(err)
	}
	b := neutralFixture(t)
	b.h.Name = "kind-compose"
	b.h.Cache = cache.Cache{}
	b.h.Mirrors, b.h.DevKeys = a.h.Mirrors, a.h.DevKeys
	pb, err := b.h.Plugin(t.Context(), neutral)
	if err != nil {
		t.Fatal(err)
	}
	if pa != pb {
		t.Fatalf("chaos-lab runs %s and kind-compose %s; want one copy", pa, pb)
	}
	if a.h.LockPath == b.h.LockPath {
		t.Fatal("the hosts share a lock")
	}
	for _, l := range []string{a.h.LockPath, b.h.LockPath} {
		if _, err = os.Stat(l); err != nil {
			t.Fatalf("lock %s: %v", l, err)
		}
	}
}

// What one host still runs survives a prune another host runs.
func TestPruneByAnotherHostKeepsWhatAHostUses(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "binary")
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatal(err)
	}
	bin := digest.FromBytes([]byte("binary"))
	if err := os.Remove(f.h.LockPath); err != nil {
		t.Fatal(err)
	}
	f.h.InUse = func() ([]digest.Digest, error) { return []digest.Digest{bin}, nil }
	if err := f.h.RecordInUse(); err != nil {
		t.Fatal(err)
	}

	other := &host.Host{Name: "kind-compose", Cache: f.h.Cache, Stderr: f.stderr}
	removed, err := other.Prune(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range removed {
		if d == bin {
			t.Fatalf("kind-compose's prune removed %s, which chaos-lab still runs", bin)
		}
	}
	if len(removed) != 2 {
		t.Fatalf("Prune removed %v; want the manifest and config", removed)
	}
}

// A link in the shared dev file reaches every host; a host's own file wins.
func TestSharedDevFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(devconfig.EnvVar("chaos-lab"), "")
	t.Setenv(devconfig.EnvVar(devconfig.Shared), "")
	shared := filepath.Join(t.TempDir(), "shared-build")
	own := filepath.Join(t.TempDir(), "own-build")
	for _, b := range []string{shared, own} {
		if err := os.WriteFile(b, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
			t.Fatal(err)
		}
	}
	link := func(name, bin string) string {
		t.Helper()
		p, err := devconfig.Path(name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := devconfig.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if err = d.Link("ghcr.io/"+repo, bin); err != nil {
			t.Fatal(err)
		}
		if err = d.Save(p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sharedPath := link(devconfig.Shared, shared)

	f := newFixture(t, layoutMirror(t))
	if err := f.h.LoadDev(); err != nil {
		t.Fatal(err)
	}
	if got, err := f.h.Plugin(t.Context(), short); err != nil || got != shared {
		t.Fatalf("Plugin = %q, %v; want the shared link", got, err)
	}
	if env := f.h.PluginEnv(); len(env) != 1 || env[0] != "PLUGIN_REGISTRY_DEV_OVERRIDES="+sharedPath {
		t.Fatalf("PluginEnv = %q", env)
	}

	ownPath := link("chaos-lab", own)
	f = newFixture(t, layoutMirror(t))
	if err := f.h.LoadDev(); err != nil {
		t.Fatal(err)
	}
	if got, err := f.h.Plugin(t.Context(), short); err != nil || got != own {
		t.Fatalf("Plugin = %q, %v; want the host's own link", got, err)
	}
	want := []string{"CHAOS_LAB_DEV_OVERRIDES=" + ownPath, "PLUGIN_REGISTRY_DEV_OVERRIDES=" + sharedPath}
	if env := f.h.PluginEnv(); strings.Join(env, " ") != strings.Join(want, " ") {
		t.Fatalf("PluginEnv = %q; want %q", env, want)
	}
}
