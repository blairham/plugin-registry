// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package artifact_test

import (
	"errors"
	"os"
	"testing"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
)

func kafka(v string) artifact.FragmentConfig {
	return artifact.FragmentConfig{
		Name: "kafka", Version: v, Schema: artifact.FragmentSchema,
		Requires: artifact.FragmentRequires{
			Fragments: map[string]artifact.FragmentDependency{"zk": {From: "kind-compose/fragment/zookeeper", Version: "^3"}},
			Plugins:   map[string]string{"kind-compose/provider/kind-aws": "^0.9"},
		},
	}
}

func TestPublishResolveInstallFragment(t *testing.T) {
	src := layoutTarget(t)
	d, err := artifact.PublishFragment(t.Context(), src, kafka("2.0.0"), []byte("kafka files"), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := artifact.ResolveFragment(t.Context(), src, "2.0.0")
	if err != nil || string(got) != string(d.Digest) {
		t.Fatalf("ResolveFragment = %s, %v; published %s", got, err, d.Digest)
	}
	c := cache.Cache{Dir: t.TempDir()}
	f, err := artifact.InstallFragment(t.Context(), src, c, got)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f.Files); string(b) != "kafka files" {
		t.Fatalf("files = %q", b)
	}
	if f.Config.Requires.Fragments["zk"].Version != "^3" ||
		f.Config.Requires.Plugins["kind-compose/provider/kind-aws"] != "^0.9" {
		t.Fatalf("config = %+v", f.Config)
	}
	// Installed once, it installs again with no source at all.
	if _, err = artifact.InstallFragment(t.Context(), nil, c, got); err != nil {
		t.Fatalf("offline: %v", err)
	}
	if _, err = artifact.PublishFragment(
		t.Context(),
		src,
		kafka("2.0.0"),
		[]byte("other"),
		nil,
	); !errors.Is(
		err,
		artifact.ErrExists,
	) {
		t.Fatalf("re-publish = %v", err)
	}
}

func TestAPluginIsNotAFragment(t *testing.T) {
	src := layoutTarget(t)
	if _, err := artifact.Publish(t.Context(), src, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	// A plugin version is an image index, not a fragment manifest.
	if _, err := artifact.ResolveFragment(t.Context(), src, "0.7.0"); !errors.Is(err, artifact.ErrNotFragment) {
		t.Fatalf("ResolveFragment of a plugin = %v", err)
	}
	// And a plugin's platform manifest is not one either.
	idx, err := artifact.Inspect(t.Context(), src, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	_, err = artifact.FragmentConfigOf(
		t.Context(),
		src,
		cache.Cache{Dir: t.TempDir()},
		idx.Platforms[linux.String()],
	)
	if !errors.Is(err, artifact.ErrNotFragment) {
		t.Fatalf("FragmentConfigOf a plugin manifest = %v", err)
	}
}

func TestFragmentConfigValidate(t *testing.T) {
	bad := map[string]artifact.FragmentConfig{
		"schema":      {Name: "kafka", Version: "2.0.0", Schema: 2},
		"no name":     {Version: "2.0.0", Schema: artifact.FragmentSchema},
		"bad version": {Name: "kafka", Version: "2", Schema: artifact.FragmentSchema},
		"dependency without from": {
			Name: "kafka", Version: "2.0.0", Schema: artifact.FragmentSchema,
			Requires: artifact.FragmentRequires{Fragments: map[string]artifact.FragmentDependency{"zk": {Version: "^3"}}},
		},
		"bad plugin range": {
			Name: "kafka", Version: "2.0.0", Schema: artifact.FragmentSchema,
			Requires: artifact.FragmentRequires{Plugins: map[string]string{"kind-compose/provider/kind-aws": "soon"}},
		},
	}
	for name, cfg := range bad {
		if err := cfg.Validate(); !errors.Is(err, artifact.ErrNotFragment) {
			t.Errorf("%s: Validate = %v", name, err)
		}
	}
	if err := kafka("2.0.0").Validate(); err != nil {
		t.Errorf("a good config: %v", err)
	}
}
