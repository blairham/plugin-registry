// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package artifact_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
)

const repo = "acme/chaos-lab/provider/kind-compose"

var (
	linux = artifact.Platform{OS: "linux", Architecture: "amd64"}
	mac   = artifact.Platform{OS: "darwin", Architecture: "arm64"}
)

func base(v string) artifact.Config {
	return artifact.Config{
		Host: "chaos-lab", Kind: "provider", Name: "kind-compose", Version: v, Protocol: 1,
		Requires: map[string]string{"kind-compose": "^0.4"},
	}
}

func bins(v string) []artifact.Binary {
	return []artifact.Binary{
		{Platform: linux, Data: []byte("#!/bin/sh\necho linux " + v + "\n")},
		{Platform: mac, Data: []byte("#!/bin/sh\necho mac " + v + "\n")},
	}
}

func layout(t *testing.T) (string, source.Target) {
	t.Helper()
	dir := t.TempDir()
	s, err := source.Open(t.Context(), source.LayoutScheme+dir, repo, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return dir, s
}

func layoutTarget(t *testing.T) source.Target {
	t.Helper()
	_, s := layout(t)
	return s
}

// remoteRegistry is an in-memory OCI registry over HTTP, read without
// credentials, as GHCR is for a public package.
func remoteRegistry(t *testing.T) source.Target {
	t.Helper()
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, err := source.Open(t.Context(), u.Host, repo, source.Options{PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPublishInspectInstall(t *testing.T) {
	for name, open := range map[string]func(*testing.T) source.Target{
		"layout": layoutTarget,
		"remote": remoteRegistry,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := open(t)
			if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
				t.Fatal(err)
			}
			tags, err := source.Tags(ctx, s)
			if err != nil || !slices.Contains(tags, "0.7.0") {
				t.Fatalf("Tags = %v, %v", tags, err)
			}
			idx, err := artifact.Inspect(ctx, s, "0.7.0")
			if err != nil {
				t.Fatal(err)
			}
			if len(idx.Platforms) != 2 {
				t.Fatalf("platforms = %v", idx.Platforms)
			}
			// Inspecting by the index digest finds the same index.
			again, err := artifact.Inspect(ctx, s, idx.Digest.String())
			if err != nil || again.Digest != idx.Digest {
				t.Fatalf("Inspect by digest = %v, %v", again, err)
			}

			c := cache.Cache{Dir: t.TempDir()}
			got, err := artifact.Install(ctx, s, c, idx.Platforms[linux.String()], linux)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(got.Path)
			if err != nil || string(b) != "#!/bin/sh\necho linux 0.7.0\n" {
				t.Fatalf("binary = %q, %v", b, err)
			}
			if got.Config.Requires["kind-compose"] != "^0.4" || got.Config.Platform != linux {
				t.Fatalf("config = %+v", got.Config)
			}
		})
	}
}

func TestInstallOfflineWithTheSourceGone(t *testing.T) {
	ctx := t.Context()
	dir, s := layout(t)
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	idx, err := artifact.Inspect(ctx, s, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	m := idx.Platforms[mac.String()]
	c := cache.Cache{Dir: t.TempDir()}

	// Before anything is cached, no source means no install: the offline path
	// is not passing because it never needs the cache.
	if _, err = artifact.Install(ctx, nil, c, m, mac); !errors.Is(err, artifact.ErrOffline) {
		t.Fatalf("uncached offline install = %v; want ErrOffline", err)
	}
	if _, err = artifact.Install(ctx, s, c, m, mac); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	got, err := artifact.Install(ctx, nil, c, m, mac)
	if err != nil {
		t.Fatalf("offline install with the source deleted: %v", err)
	}
	if b, _ := os.ReadFile(got.Path); string(b) != "#!/bin/sh\necho mac 0.7.0\n" {
		t.Fatalf("binary = %q", b)
	}
}

func TestPublishRefusesAnExistingVersion(t *testing.T) {
	ctx := t.Context()
	_, s := layout(t)
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("other"), nil); !errors.Is(err, artifact.ErrExists) {
		t.Fatalf("republish = %v; want ErrExists", err)
	}
	if _, err := artifact.Publish(ctx, s, base("v0.8.0"), bins("x"), nil); err == nil {
		t.Fatal("published a version spelled with a v")
	}
}

func TestInstallRefusesTheWrongPlatform(t *testing.T) {
	ctx := t.Context()
	_, s := layout(t)
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	idx, err := artifact.Inspect(ctx, s, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	_, err = artifact.Install(ctx, s, cache.Cache{Dir: t.TempDir()}, idx.Platforms[linux.String()], mac)
	if !errors.Is(err, artifact.ErrPlatform) {
		t.Fatalf("Install(linux manifest, want mac) = %v; want ErrPlatform", err)
	}
}

func TestInstallRefusesTamperedContent(t *testing.T) {
	ctx := t.Context()
	dir, s := layout(t)
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	idx, err := artifact.Inspect(ctx, s, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	// Overwrite the linux binary's blob in the layout with other bytes of the
	// same length, so only the digest check can notice.
	layer := digest.FromBytes(bins("0.7.0")[0].Data)
	p := filepath.Join(dir, filepath.FromSlash(repo), "blobs", "sha256", layer.Hex())
	if _, err = os.Stat(p); err != nil {
		t.Fatalf("the instrument cannot find the blob it means to tamper with: %v", err)
	}
	evil := []byte("#!/bin/sh\necho evil 0.7.0\n")
	if err = os.Chmod(p, 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	if err = os.WriteFile(p, evil, 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	_, err = artifact.Install(ctx, s, cache.Cache{Dir: t.TempDir()}, idx.Platforms[linux.String()], linux)
	var mm *digest.MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("Install(tampered) = %v; want a digest mismatch", err)
	}
}

func TestInstallRefusesAContainerImage(t *testing.T) {
	ctx := t.Context()
	_, s := layout(t)
	// An ordinary image manifest: a container image's config media type.
	cfg := []byte(`{"architecture":"amd64","os":"linux"}`)
	cd := pushRaw(ctx, t, s, "application/vnd.oci.image.config.v1+json", cfg)
	ld := pushRaw(ctx, t, s, "application/vnd.oci.image.layer.v1.tar", []byte("layer"))
	man, err := json.Marshal(ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    cd,
		Layers:    []ocispec.Descriptor{ld},
	})
	if err != nil {
		t.Fatal(err)
	}
	md := pushRaw(ctx, t, s, ocispec.MediaTypeImageManifest, man)
	_, err = artifact.Install(ctx, s, cache.Cache{Dir: t.TempDir()}, digest.Digest(md.Digest), linux)
	if !errors.Is(err, artifact.ErrNotPlugin) {
		t.Fatalf("Install(container image) = %v; want ErrNotPlugin", err)
	}
}

func pushRaw(ctx context.Context, t *testing.T, s source.Target, mt string, b []byte) ocispec.Descriptor {
	t.Helper()
	d := content.NewDescriptorFromBytes(mt, b)
	if err := s.Push(ctx, d, bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	return d
}
