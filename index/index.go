// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package index reads, builds and publishes the advisory plugin index.
//
// The index is one JSON document, pushed as a signed OCI artifact to
// "<registry>/<namespace>/registry-index:latest". It lists every published
// plugin version with its digest and platforms, and the yank and deprecation
// notices kept beside the workflow that builds it.
//
// Nothing needs it to resolve or run: a host that cannot fetch or verify it
// resolves exactly as it would without it. When it is available, the
// resolver refuses yanked versions, warns on deprecated ones, and checks every
// digest it pins against the index's, which is a second, independent check
// against a moved tag.
package index

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

const (
	// Name is the index's repository name within a namespace.
	Name = "registry-index"
	// Tag is the tag the current index is pushed to.
	Tag = "latest"
	// ArtifactType marks the index artifact.
	ArtifactType = "application/vnd.blairham.plugin-index.v1"
	// MediaType is the media type of the index document layer.
	MediaType = "application/vnd.blairham.plugin-index.v1+json"
	// Ref is the git ref the index must be signed from: the default branch of
	// the repository whose workflow builds it.
	Ref = "refs/heads/main"

	maxDocument = 16 << 20
)

// ErrNotIndex reports an artifact that is not a plugin index.
var ErrNotIndex = errors.New("not a plugin index")

// Document is the index.
type Document struct {
	Generated time.Time `json:"generated"`
	// Plugins is keyed by "<host>/<kind>/<name>": the index is per namespace.
	Plugins map[string]Plugin `json:"plugins"`
	// Skipped lists the catalog plugins Build could not read, and why. It is
	// a report on the build, not part of the index.
	Skipped []string `json:"-"`
}

// Plugin is one plugin's entry.
type Plugin struct {
	Versions    map[string]Release `json:"versions"`
	Description string             `json:"description,omitempty"`
	Source      string             `json:"source,omitempty"`
}

// Release is one published version.
type Release struct {
	Digest     digest.Digest `json:"digest"`
	Yanked     string        `json:"yanked,omitempty"`
	Deprecated string        `json:"deprecated,omitempty"`
	Platforms  []string      `json:"platforms"`
}

// Key is the index key for an address.
func Key(a address.Address) string { return a.Host + "/" + a.Kind + "/" + a.Name }

// Repository is the index's repository for a namespace.
func Repository(namespace string) string { return namespace + "/" + Name }

// Release returns what the index says about version v of a, and whether it
// knows that version at all.
func (d *Document) Release(a address.Address, v version.Version) (Release, bool) {
	if d == nil {
		return Release{}, false
	}
	p, ok := d.Plugins[Key(a)]
	if !ok {
		return Release{}, false
	}
	r, ok := p.Versions[v.String()]
	return r, ok
}

// Search returns the keys of plugins whose key, description or source
// contains text, case folded, sorted.
func (d *Document) Search(text string) []string {
	text = strings.ToLower(text)
	var out []string
	for k, p := range d.Plugins {
		hay := strings.ToLower(k + "\n" + p.Description + "\n" + p.Source)
		if strings.Contains(hay, text) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Latest returns the highest version of the plugin at key that is neither
// yanked nor a pre-release, and false when there is none.
func (d *Document) Latest(key string) (string, bool) {
	p, ok := d.Plugins[key]
	if !ok {
		return "", false
	}
	tags := make([]string, 0, len(p.Versions))
	for v, r := range p.Versions {
		if r.Yanked == "" {
			tags = append(tags, v)
		}
	}
	c, err := version.ParseConstraint("latest")
	if err != nil {
		return "", false
	}
	v, err := version.Select(tags, c, nil)
	if err != nil {
		return "", false
	}
	return v.String(), true
}

// Validate checks a document read from anywhere.
func (d *Document) Validate() error {
	for k, p := range d.Plugins {
		if strings.Count(k, "/") != 2 {
			return fmt.Errorf("index key %q: want <host>/<kind>/<name>", k)
		}
		for v, r := range p.Versions {
			if _, err := version.Parse(v); err != nil {
				return fmt.Errorf("index %s: %w", k, err)
			}
			if _, err := digest.Parse(string(r.Digest)); err != nil {
				return fmt.Errorf("index %s %s: %w", k, v, err)
			}
		}
	}
	return nil
}

// Marshal encodes d deterministically.
func (d *Document) Marshal() ([]byte, error) {
	for _, p := range d.Plugins {
		for _, r := range p.Versions {
			slices.Sort(r.Platforms)
		}
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Push writes d to dst and tags it Tag, returning the manifest's descriptor:
// the subject to sign.
func Push(ctx context.Context, dst source.Target, d *Document) (ocispec.Descriptor, error) {
	if err := d.Validate(); err != nil {
		return ocispec.Descriptor{}, err
	}
	doc, err := d.Marshal()
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	cfg, err := push(ctx, dst, ocispec.MediaTypeEmptyJSON, ocispec.DescriptorEmptyJSON.Data)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	layer, err := push(ctx, dst, MediaType, doc)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	mb, err := json.Marshal(ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: ArtifactType,
		Config:       cfg,
		Layers:       []ocispec.Descriptor{layer},
		Annotations:  map[string]string{ocispec.AnnotationCreated: d.Generated.UTC().Format(time.RFC3339)},
	})
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	m, err := push(ctx, dst, ocispec.MediaTypeImageManifest, mb)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	return m, dst.Tag(ctx, m, Tag)
}

func push(ctx context.Context, dst source.Target, mediaType string, b []byte) (ocispec.Descriptor, error) {
	d := content.NewDescriptorFromBytes(mediaType, b)
	if err := dst.Push(ctx, d, bytes.NewReader(b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return ocispec.Descriptor{}, fmt.Errorf("pushing %s: %w", mediaType, err)
	}
	return d, nil
}

// Verifier checks the signature on the index manifest; signature.Verifier's
// VerifyRef satisfies it.
type Verifier func(ctx context.Context, src source.Source, subject digest.Digest) error

// Fetch reads the current index from src and verifies its signature before
// parsing anything.
func Fetch(ctx context.Context, src source.Source, verify Verifier) (*Document, error) {
	m, err := source.Resolve(ctx, src, Tag)
	if err != nil {
		return nil, err
	}
	if m.MediaType != ocispec.MediaTypeImageManifest {
		return nil, fmt.Errorf("%w: %s", ErrNotIndex, m.MediaType)
	}
	if err = verify(ctx, src, digest.Digest(m.Digest)); err != nil {
		return nil, fmt.Errorf("index signature: %w", err)
	}
	mb, err := content.FetchAll(ctx, src, m)
	if err != nil {
		return nil, err
	}
	var man ocispec.Manifest
	if err = json.Unmarshal(mb, &man); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotIndex, err)
	}
	if man.ArtifactType != ArtifactType || len(man.Layers) != 1 || man.Layers[0].MediaType != MediaType {
		return nil, ErrNotIndex
	}
	if man.Layers[0].Size > maxDocument {
		return nil, fmt.Errorf("%w: %d bytes", ErrNotIndex, man.Layers[0].Size)
	}
	b, err := content.FetchAll(ctx, src, man.Layers[0])
	if err != nil {
		return nil, err
	}
	var d Document
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotIndex, err)
	}
	if verr := d.Validate(); verr != nil {
		return nil, verr
	}
	return &d, nil
}
