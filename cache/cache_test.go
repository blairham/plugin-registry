// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cache_test

import (
	"errors"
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

func TestDefaultDirHonoursXDG(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	got, err := cache.DefaultDir()
	if err != nil || got != filepath.Join(dir, "blairham", "plugins") {
		t.Fatalf("DefaultDir = %q, %v", got, err)
	}
}
