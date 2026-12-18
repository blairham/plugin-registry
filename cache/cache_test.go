// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cache_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
)

func TestPutGet(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	body := "#!/bin/sh\necho plugin\n"
	d := digest.FromBytes([]byte(body))

	if _, err := c.Get(d); !errors.Is(err, cache.ErrNotFound) {
		t.Fatalf("Get before Put = %v; want ErrNotFound", err)
	}
	p, err := c.Put(d, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(d)
	if err != nil || got != p {
		t.Fatalf("Get = %q, %v; want %q", got, err, p)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o555 {
		t.Fatalf("entry mode = %v, %v; want 0555", fi.Mode(), err)
	}
	// A second Put of the same digest is a verified no-op.
	if p2, err := c.Put(d, strings.NewReader("ignored")); err != nil || p2 != p {
		t.Fatalf("second Put = %q, %v", p2, err)
	}
}

func TestPutRejectsWrongContent(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	want := digest.FromBytes([]byte("the real plugin"))
	_, err := c.Put(want, strings.NewReader("something else"))
	var mm *digest.MismatchError
	if !errors.As(err, &mm) || mm.Want != want {
		t.Fatalf("Put = %v; want a digest mismatch", err)
	}
	if _, err := c.Get(want); !errors.Is(err, cache.ErrNotFound) {
		t.Fatalf("wrong content was left in the cache: %v", err)
	}
	// Nothing half-written is left behind either.
	ents, _ := os.ReadDir(filepath.Join(c.Dir, digest.Algorithm))
	if len(ents) != 0 {
		t.Fatalf("leftover files: %v", ents)
	}
}

func TestGetRefusesTamperedEntry(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	d := digest.FromBytes([]byte("original"))
	p, err := c.Put(d, strings.NewReader("original"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("tampered"), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	var mm *digest.MismatchError
	if _, err := c.Get(d); !errors.As(err, &mm) {
		t.Fatalf("Get(tampered) = %v; want a digest mismatch", err)
	}
}

func TestPrune(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	keep := digest.FromBytes([]byte("keep"))
	drop := digest.FromBytes([]byte("drop"))
	for _, s := range []string{"keep", "drop"} {
		if _, err := c.Put(digest.FromBytes([]byte(s)), strings.NewReader(s)); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := c.Prune(func(d digest.Digest) bool { return d == keep })
	if err != nil || len(removed) != 1 || removed[0] != drop {
		t.Fatalf("Prune = %v, %v; want [%s]", removed, err, drop)
	}
	if _, err := c.Get(keep); err != nil {
		t.Fatalf("kept entry gone: %v", err)
	}
}

func TestDefaultDirIsPerHostData(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	got, err := cache.DefaultDir("chaos-lab")
	if err != nil || got != filepath.Join(dir, "chaos-lab", "plugins", "registry") {
		t.Fatalf("DefaultDir = %q, %v", got, err)
	}
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	got, err = cache.DefaultDir("kind-compose")
	if err != nil || got != filepath.Join(home, ".local", "share", "kind-compose", "plugins", "registry") {
		t.Fatalf("DefaultDir without XDG_DATA_HOME = %q, %v", got, err)
	}
	for _, bad := range []string{"", "..", "a/b", ".hidden"} {
		if _, err := cache.DefaultDir(bad); err == nil {
			t.Errorf("DefaultDir(%q) accepted", bad)
		}
	}
}

// TestLinkNamesThePlugin: a stored binary is linked at its readable path, the
// link is reused, a tampered link is replaced, and a path that is not a
// plugin path is refused.
func TestLinkNamesThePlugin(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	data := []byte("the plugin")
	d := digest.FromBytes(data)
	if _, err := c.Put(d, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("blairham", "provider", "k3s", "0.1.0", "k3s-provider")
	p, err := c.Link(d, rel)
	if err != nil || p != filepath.Join(c.Dir, rel) {
		t.Fatalf("Link = %q, %v", p, err)
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, data) {
		t.Fatalf("linked content %q", got)
	}
	if p2, lerr := c.Link(d, rel); lerr != nil || p2 != p {
		t.Fatalf("second Link = %q, %v", p2, lerr)
	}

	// Something else at the path is replaced, not run.
	if err = os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, []byte("tampered"), 0o700); err != nil { //nolint:gosec // a test binary
		t.Fatal(err)
	}
	if _, err = c.Link(d, rel); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, data) {
		t.Fatalf("a tampered link was kept: %q", got)
	}

	for _, bad := range []string{"k3s-provider", "../x/a/b/c/d", filepath.Join("blobs", "a", "b", "c", "d")} {
		if _, err := c.Link(d, bad); err == nil {
			t.Errorf("Link(%q) accepted", bad)
		}
	}
	if _, err := c.Link(digest.FromBytes([]byte("absent")), rel); !errors.Is(err, cache.ErrNotFound) {
		t.Errorf("Link of an absent digest: %v", err)
	}
}

// TestPruneRemovesLinks: a pruned digest loses its readable link too, and
// the empty directories go with it; a kept one and files that are not links
// stay.
func TestPruneRemovesLinks(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	put := func(s, rel string) (digest.Digest, string) {
		d := digest.FromBytes([]byte(s))
		if _, err := c.Put(d, bytes.NewReader([]byte(s))); err != nil {
			t.Fatal(err)
		}
		p, err := c.Link(d, rel)
		if err != nil {
			t.Fatal(err)
		}
		return d, p
	}
	keep, kept := put("keep", filepath.Join("acme", "provider", "a", "1.0.0", "a-provider"))
	_, dropped := put("drop", filepath.Join("acme", "provider", "b", "1.0.0", "b-provider"))
	other := filepath.Join(c.Dir, "plugin-locks.txt")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Prune(func(d digest.Digest) bool { return d == keep }); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{kept, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was pruned: %v", p, err)
		}
	}
	if _, err := os.Stat(dropped); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dropped link survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.Dir, "acme", "provider", "b")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the dropped plugin's directory survived: %v", err)
	}
}
