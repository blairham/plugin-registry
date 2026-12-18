// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package signature attaches Sigstore bundles to plugin artifacts and verifies
// them.
//
// A bundle is an OCI artifact whose subject is the plugin's image index. GHCR
// does not serve the OCI referrers API, so bundles are found through the OCI
// 1.1 tag schema fallback: an image index tagged "sha256-<hex of subject>"
// listing every bundle manifest for that subject. Each manifest's subject is
// checked against the digest being verified, so a re-pointed attachment tag can
// at worst hide a signature, which fails closed.
package signature

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/source"
)

// BundleMediaType is the Sigstore bundle format this package writes and reads.
const BundleMediaType = "application/vnd.dev.sigstore.bundle.v0.3+json"

const (
	maxIndexSize    = 1 << 20
	maxManifestSize = 1 << 20
	maxBundleSize   = 1 << 20
)

// ErrUnsigned reports a subject with no bundle attached.
var ErrUnsigned = errors.New("no signature attached")

// Tag is the tag-schema tag that lists subject's attachments.
func Tag(subject digest.Digest) string { return digest.Algorithm + "-" + subject.Hex() }

// Attach pushes bundle as an artifact whose subject is subject, and adds it to
// the subject's tag-schema index.
func Attach(ctx context.Context, dst source.Target, subject ocispec.Descriptor, bundle []byte) error {
	cfg, err := pushBytes(ctx, dst, ocispec.MediaTypeEmptyJSON, ocispec.DescriptorEmptyJSON.Data)
	if err != nil {
		return err
	}
	layer, err := pushBytes(ctx, dst, BundleMediaType, bundle)
	if err != nil {
		return err
	}
	subj := ocispec.Descriptor{MediaType: subject.MediaType, Digest: subject.Digest, Size: subject.Size}
	mb, err := json.Marshal(ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: BundleMediaType,
		Config:       cfg,
		Layers:       []ocispec.Descriptor{layer},
		Subject:      &subj,
	})
	if err != nil {
		return err
	}
	md, err := pushBytes(ctx, dst, ocispec.MediaTypeImageManifest, mb)
	if err != nil {
		return err
	}
	md.ArtifactType = BundleMediaType

	tag := Tag(digest.Digest(subject.Digest))
	idx := ocispec.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageIndex}
	existing, rerr := dst.Resolve(ctx, tag)
	switch {
	case rerr == nil:
		b, ferr := content.FetchAll(ctx, dst, existing)
		if ferr != nil {
			return ferr
		}
		if err = json.Unmarshal(b, &idx); err != nil {
			return fmt.Errorf("attachment index %s: %w", tag, err)
		}
	case !errors.Is(rerr, errdef.ErrNotFound):
		return rerr
	}
	for _, m := range idx.Manifests {
		if m.Digest == md.Digest {
			return nil
		}
	}
	idx.Manifests = append(idx.Manifests, md)
	ib, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	id, err := pushBytes(ctx, dst, ocispec.MediaTypeImageIndex, ib)
	if err != nil {
		return err
	}
	return dst.Tag(ctx, id, tag)
}

func pushBytes(ctx context.Context, dst source.Target, mediaType string, b []byte) (ocispec.Descriptor, error) {
	d := content.NewDescriptorFromBytes(mediaType, b)
	if err := dst.Push(ctx, d, bytes.NewReader(b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return ocispec.Descriptor{}, fmt.Errorf("pushing %s: %w", mediaType, err)
	}
	return d, nil
}

// Bundles returns every bundle attached to subject. A manifest listed under
// the subject's tag whose own subject is a different digest is ignored.
func Bundles(ctx context.Context, src source.Source, subject digest.Digest) ([][]byte, error) {
	d, err := source.Resolve(ctx, src, Tag(subject))
	if errors.Is(err, source.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrUnsigned, subject)
	}
	if err != nil {
		return nil, err
	}
	if d.Size > maxIndexSize {
		return nil, fmt.Errorf("attachment index of %d bytes", d.Size)
	}
	b, err := content.FetchAll(ctx, src, d)
	if err != nil {
		return nil, err
	}
	var idx ocispec.Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("attachment index: %w", err)
	}
	var out [][]byte
	for _, m := range idx.Manifests {
		if m.ArtifactType != BundleMediaType || m.Size > maxManifestSize {
			continue
		}
		bundle, ok, err := fetchBundle(ctx, src, m, subject)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, bundle)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrUnsigned, subject)
	}
	return out, nil
}

func fetchBundle(
	ctx context.Context,
	src source.Source,
	m ocispec.Descriptor,
	subject digest.Digest,
) ([]byte, bool, error) {
	mb, err := content.FetchAll(ctx, src, m)
	if err != nil {
		return nil, false, err
	}
	var man ocispec.Manifest
	if err = json.Unmarshal(mb, &man); err != nil {
		return nil, false, nil //nolint:nilerr // not a bundle manifest; skip it
	}
	if man.Subject == nil || digest.Digest(man.Subject.Digest) != subject {
		return nil, false, nil
	}
	if len(man.Layers) != 1 || man.Layers[0].MediaType != BundleMediaType || man.Layers[0].Size > maxBundleSize {
		return nil, false, nil
	}
	b, err := content.FetchAll(ctx, src, man.Layers[0])
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}
