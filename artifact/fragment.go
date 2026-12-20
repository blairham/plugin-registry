// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package artifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// Fragment media types. A fragment version is one image manifest, the same on
// every platform: its config is what a host reads (FragmentConfig), and its one
// layer is the fragment's files, which only a renderer reads.
const (
	FragmentArtifactType    = "application/vnd.blairham.fragment.v1"
	FragmentConfigMediaType = "application/vnd.blairham.fragment.config.v1+json"
	FragmentLayerMediaType  = "application/vnd.blairham.fragment.content.v1.tar"
)

// FragmentSchema is the fragment config schema this package reads and writes.
const FragmentSchema = 1

// ErrNotFragment reports an artifact that is not a fragment of this format.
var ErrNotFragment = errors.New("not a fragment artifact")

// FragmentConfig is everything a host needs to know about a fragment version
// without reading its files: who it is, and what it requires.
type FragmentConfig struct {
	Requires FragmentRequires `json:"requires,omitzero"`
	Name     string           `json:"name"`
	Version  string           `json:"version"`
	Schema   int              `json:"schema"`
}

// FragmentRequires is what a fragment needs beside itself.
type FragmentRequires struct {
	// Fragments are keyed by the name the fragment gives the dependency.
	Fragments map[string]FragmentDependency `json:"fragments,omitempty"`
	// Plugins maps a plugin address to the version range the fragment needs.
	// A host checks that the project already requires each one; it never adds
	// one to the lock.
	Plugins map[string]string `json:"plugins,omitempty"`
}

// FragmentDependency is one fragment another fragment requires.
type FragmentDependency struct {
	// From is the dependency's address. A three-segment address takes the
	// requiring fragment's registry and namespace.
	From string `json:"from"`
	// Version is a constraint.
	Version string `json:"version"`
}

// Validate checks what a resolver will trust.
func (c FragmentConfig) Validate() error {
	if c.Schema != FragmentSchema {
		return fmt.Errorf("%w: schema %d, this build reads %d", ErrNotFragment, c.Schema, FragmentSchema)
	}
	if c.Name == "" {
		return fmt.Errorf("%w: no name", ErrNotFragment)
	}
	if _, err := version.Parse(c.Version); err != nil {
		return fmt.Errorf("%w: %w", ErrNotFragment, err)
	}
	for n, d := range c.Requires.Fragments {
		if d.From == "" {
			return fmt.Errorf("%w: requires.fragments.%s: no from", ErrNotFragment, n)
		}
		if _, err := version.ParseConstraint(d.Version); err != nil {
			return fmt.Errorf("%w: requires.fragments.%s: %w", ErrNotFragment, n, err)
		}
	}
	for a, c := range c.Requires.Plugins {
		if _, err := version.ParseConstraint(c); err != nil {
			return fmt.Errorf("%w: requires.plugins.%s: %w", ErrNotFragment, a, err)
		}
	}
	return nil
}

// PublishFragment pushes cfg's version as one manifest whose layer is files (a
// tar), and tags it. As with plugins, a version whose tag exists is refused.
func PublishFragment(
	ctx context.Context,
	dst source.Target,
	cfg FragmentConfig,
	files []byte,
	annotations map[string]string,
) (ocispec.Descriptor, error) {
	if err := cfg.Validate(); err != nil {
		return ocispec.Descriptor{}, err
	}
	if _, err := dst.Resolve(ctx, cfg.Version); err == nil {
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s %s", ErrExists, cfg.Name, cfg.Version)
	} else if !errors.Is(err, errdef.ErrNotFound) {
		return ocispec.Descriptor{}, fmt.Errorf("checking for %s: %w", cfg.Version, err)
	}
	cb, err := json.Marshal(cfg)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	cfgDesc, err := push(ctx, dst, FragmentConfigMediaType, cb)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	layer, err := push(ctx, dst, FragmentLayerMediaType, files)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	m := ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: FragmentArtifactType,
		Config:       cfgDesc,
		Layers:       []ocispec.Descriptor{layer},
		Annotations:  annotations,
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	md, err := push(ctx, dst, ocispec.MediaTypeImageManifest, mb)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	if err := dst.Tag(ctx, md, cfg.Version); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("tagging %s: %w", cfg.Version, err)
	}
	return md, nil
}

// ResolveFragment resolves ref (a version tag or a manifest digest) to the
// fragment manifest's digest. It reads nothing but the descriptor.
func ResolveFragment(ctx context.Context, src source.Source, ref string) (digest.Digest, error) {
	d, err := source.Resolve(ctx, src, ref)
	if err != nil {
		return "", err
	}
	if d.MediaType != ocispec.MediaTypeImageManifest {
		return "", fmt.Errorf("%w: %s is %s, not an image manifest", ErrNotFragment, ref, d.MediaType)
	}
	return digest.Parse(string(d.Digest))
}

// Fragment is a fragment version read through the cache.
type Fragment struct {
	// Digest is the manifest's digest: what a lock pins.
	Digest digest.Digest
	// Files is the layer (a tar) in the cache's content store.
	Files  string
	Config FragmentConfig
}

// FragmentConfigOf reads the config of the fragment manifest m through the
// cache, fetching from src what the cache lacks (src may be nil: offline).
func FragmentConfigOf(ctx context.Context, src source.Source, c cache.Cache, m digest.Digest) (FragmentConfig, error) {
	_, cfg, err := fragmentManifest(ctx, src, c, m)
	return cfg, err
}

// InstallFragment makes the files of fragment manifest m available from the
// cache, fetching from src what the cache lacks (src may be nil: offline).
func InstallFragment(ctx context.Context, src source.Source, c cache.Cache, m digest.Digest) (Fragment, error) {
	man, cfg, err := fragmentManifest(ctx, src, c, m)
	if err != nil {
		return Fragment{}, err
	}
	layer := man.Layers[0]
	path, err := store(ctx, src, c, digest.Digest(layer.Digest), &layer)
	if err != nil {
		return Fragment{}, fmt.Errorf("files: %w", err)
	}
	return Fragment{Digest: m, Files: path, Config: cfg}, nil
}

func fragmentManifest(
	ctx context.Context,
	src source.Source,
	c cache.Cache,
	m digest.Digest,
) (ocispec.Manifest, FragmentConfig, error) {
	mb, err := blob(ctx, src, c, m, nil, maxManifestSize)
	if err != nil {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf("manifest %s: %w", m, err)
	}
	var man ocispec.Manifest
	if err = json.Unmarshal(mb, &man); err != nil {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf("%w: manifest %s: %w", ErrNotFragment, m, err)
	}
	if man.Config.MediaType != FragmentConfigMediaType {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf(
			"%w: config media type %q", ErrNotFragment, man.Config.MediaType,
		)
	}
	if len(man.Layers) != 1 || man.Layers[0].MediaType != FragmentLayerMediaType {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf(
			"%w: want one %s layer",
			ErrNotFragment,
			FragmentLayerMediaType,
		)
	}
	cb, err := blob(ctx, src, c, digest.Digest(man.Config.Digest), &man.Config, maxConfigSize)
	if err != nil {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf("config: %w", err)
	}
	var cfg FragmentConfig
	dec := json.NewDecoder(bytes.NewReader(cb))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		return ocispec.Manifest{}, FragmentConfig{}, fmt.Errorf("%w: config: %w", ErrNotFragment, err)
	}
	if verr := cfg.Validate(); verr != nil {
		return ocispec.Manifest{}, FragmentConfig{}, verr
	}
	return man, cfg, nil
}
