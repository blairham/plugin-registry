// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cache_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
)

func TestSharedDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	got, err := cache.SharedDir()
	if err != nil || got != filepath.Join(dir, "plugin-registry", "plugins") {
		t.Fatalf("SharedDir = %q, %v", got, err)
	}
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	got, err = cache.SharedDir()
	if err != nil || got != filepath.Join(home, ".local", "share", "plugin-registry", "plugins") {
		t.Fatalf("SharedDir without XDG_DATA_HOME = %q, %v", got, err)
	}
}

// Content only a legacy directory holds is verified there and copied in; the
// legacy directory is left as it was.
func TestGetReadsThroughLegacy(t *testing.T) {
	old := cache.Cache{Dir: t.TempDir()}
	body := []byte("a plugin a host fetched before the shared directory")
	d := digest.FromBytes(body)
	oldPath, err := old.Put(d, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	c := cache.Cache{Dir: t.TempDir(), Legacy: []string{t.TempDir(), old.Dir}}
	p, err := c.Get(d)
	if err != nil {
		t.Fatal(err)
	}
	if p != c.Path(d) {
		t.Fatalf("Get = %s; want it copied into %s", p, c.Path(d))
	}
	if b, rerr := os.ReadFile(oldPath); rerr != nil || !bytes.Equal(b, body) {
		t.Fatalf("the legacy entry changed: %q, %v", b, rerr)
	}
	// Without the legacy directory it is still there.
	if _, err = (cache.Cache{Dir: c.Dir}).Get(d); err != nil {
		t.Fatalf("not copied in: %v", err)
	}
}

func TestGetRefusesTamperedLegacy(t *testing.T) {
	old := cache.Cache{Dir: t.TempDir()}
	body := []byte("original")
	d := digest.FromBytes(body)
	p, err := old.Put(d, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, []byte("changed on disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := cache.Cache{Dir: t.TempDir(), Legacy: []string{old.Dir}}
	if _, err = c.Get(d); !errors.Is(err, cache.ErrNotFound) {
		t.Fatalf("Get through a tampered legacy entry = %v; want ErrNotFound", err)
	}
	if _, err = os.Stat(c.Path(d)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a tampered entry was copied in: %v", err)
	}
}
