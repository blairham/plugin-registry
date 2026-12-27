// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
)

func TestMirrorResolvesOffline(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "binary")
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	copied, err := f.h.Mirror(t.Context(), out)
	if err != nil {
		t.Fatal(err)
	}
	if len(copied) != 1 || copied[0] != "ghcr.io/"+repo+" 0.7.0" {
		t.Fatalf("Mirror copied %q", copied)
	}

	// Point at the mirror only, with an empty cache: everything comes from it.
	if err = os.RemoveAll(strings.TrimPrefix(f.mirror, source.LayoutScheme)); err != nil {
		t.Fatal(err)
	}
	f.h.Mirrors["ghcr.io/acme"] = source.LayoutScheme + out
	f.h.Cache = cache.Cache{Dir: t.TempDir()}
	p, err := f.h.Plugin(t.Context(), short)
	if err != nil {
		t.Fatalf("Plugin from the mirror: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "binary" {
		t.Fatalf("binary = %q", b)
	}
	// A fresh lock resolves from the mirror too, signature and all.
	f.h.LockPath = filepath.Join(t.TempDir(), "chaos-lab.lock")
	if _, err = f.h.Plugin(t.Context(), short); err != nil {
		t.Fatalf("resolving from the mirror: %v", err)
	}
}

func TestPruneKeepsWhatLocksPin(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "binary")
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatal(err)
	}
	junk := []byte("left over from an old version")
	jd := digest.FromBytes(junk)
	if _, err := f.h.Cache.Put(jd, bytes.NewReader(junk)); err != nil {
		t.Fatal(err)
	}
	removed, err := f.h.Prune(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != jd {
		t.Fatalf("Prune removed %v; want only %s", removed, jd)
	}
	// What remains is enough to run with the registry gone.
	if err = os.RemoveAll(strings.TrimPrefix(f.mirror, source.LayoutScheme)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.h.Plugin(t.Context(), short); err != nil {
		t.Fatalf("after prune, offline: %v", err)
	}

	// With the lock gone, everything goes.
	if err = os.Remove(f.h.LockPath); err != nil {
		t.Fatal(err)
	}
	if removed, err = f.h.Prune(t.Context()); err != nil || len(removed) != 3 {
		t.Fatalf("Prune with no lock removed %d blobs (%v); want the manifest, config and binary", len(removed), err)
	}
}

// A blob the host says it still runs survives prune with no lock pinning
// it: a project recorded that binary and will run it again.
func TestPruneKeepsWhatTheHostStillUses(t *testing.T) {
	f := newFixture(t, layoutMirror(t))
	f.publish(t, provider(2), "binary")
	p, err := f.h.Plugin(t.Context(), short)
	if err != nil {
		t.Fatal(err)
	}
	bin := digest.FromBytes([]byte("binary"))
	if err = os.Remove(f.h.LockPath); err != nil {
		t.Fatal(err)
	}
	f.h.InUse = func() ([]digest.Digest, error) { return []digest.Digest{bin}, nil }
	removed, err := f.h.Prune(t.Context())
	if err != nil || len(removed) != 2 || slices.Contains(removed, bin) {
		t.Fatalf("Prune removed %v (%v); want the manifest and config, never the binary in use", removed, err)
	}
	if b, rerr := os.ReadFile(p); rerr != nil || string(b) != "binary" {
		t.Fatalf("the binary in use, at %s: %q, %v", p, b, rerr)
	}

	f.h.InUse = func() ([]digest.Digest, error) { return nil, errors.New("a record is unreadable") }
	if removed, err = f.h.Prune(t.Context()); err == nil || len(removed) != 0 {
		t.Fatalf("Prune with InUse failing: removed %v (%v); want a refusal", removed, err)
	}
	if _, err = os.Stat(p); err != nil {
		t.Fatalf("a refused prune removed the binary: %v", err)
	}
}

func TestLoadDev(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(devconfig.EnvVar("chaos-lab"), "")
	t.Setenv(devconfig.EnvVar(devconfig.Shared), "")
	f := newFixture(t, layoutMirror(t))
	bin := filepath.Join(t.TempDir(), "kind-compose-provider")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // an executable fixture
		t.Fatal(err)
	}
	p, err := devconfig.Path("chaos-lab")
	if err != nil {
		t.Fatal(err)
	}
	d, err := devconfig.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Link(short, bin); err != nil {
		t.Fatal(err)
	}
	if err = d.Save(p); err != nil {
		t.Fatal(err)
	}
	if err = f.h.LoadDev(); err != nil {
		t.Fatal(err)
	}
	got, err := f.h.Plugin(t.Context(), short)
	if err != nil || got != bin {
		t.Fatalf("Plugin = %q, %v; want the linked binary", got, err)
	}
	if env := f.h.PluginEnv(); len(env) != 1 || env[0] != "CHAOS_LAB_DEV_OVERRIDES="+p {
		t.Fatalf("PluginEnv = %q", env)
	}
}
