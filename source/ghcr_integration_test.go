// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package source_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/source"
)

// TestGHCRAnonymous reads a public GHCR package with no credentials: the token
// handshake, a tag listing and a resolve. It reaches the network, so it runs
// only with PLUGIN_REGISTRY_IT_GHCR=1.
func TestGHCRAnonymous(t *testing.T) {
	if os.Getenv("PLUGIN_REGISTRY_IT_GHCR") != "1" {
		t.Skip("set PLUGIN_REGISTRY_IT_GHCR=1 to read from ghcr.io")
	}
	t.Setenv("GITHUB_TOKEN", "") // prove the anonymous path, whatever the shell has
	ctx := t.Context()
	s, err := source.Open(ctx, "ghcr.io", "oras-project/oras", source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	tags, err := source.Tags(ctx, s)
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	if len(tags) == 0 {
		t.Fatal("no tags: the listing returned nothing to look at")
	}
	var tag string
	for _, tg := range tags {
		if strings.HasPrefix(tg, "v1.") {
			tag = tg
		}
	}
	if tag == "" {
		t.Fatalf("no v1.x tag among %d", len(tags))
	}
	d, err := source.Resolve(ctx, s, tag)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", tag, err)
	}
	if !strings.HasPrefix(string(d.Digest), "sha256:") || d.Size == 0 {
		t.Fatalf("Resolve(%s) = %+v", tag, d)
	}
	if _, err := source.Resolve(ctx, s, "0.0.0-does-not-exist"); err == nil {
		t.Fatal("a missing tag resolved")
	}
}

// TestGHCRUnreadable: GHCR answers a package that does not exist with 403,
// the same as a private one; Tags reports both as ErrUnreadable.
func TestGHCRUnreadable(t *testing.T) {
	if os.Getenv("PLUGIN_REGISTRY_IT_GHCR") != "1" {
		t.Skip("set PLUGIN_REGISTRY_IT_GHCR=1 to read from ghcr.io")
	}
	t.Setenv("GITHUB_TOKEN", "")
	s, err := source.Open(t.Context(), "ghcr.io", "blairham/plugin-registry-it/does-not-exist", source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = source.Tags(t.Context(), s); !errors.Is(err, source.ErrUnreadable) {
		t.Fatalf("Tags(missing package) = %v; want ErrUnreadable", err)
	}
}
