// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package publish is what a plugin's release workflow runs: build the image
// index from the per-platform binaries, refuse a version that already exists,
// push it, sign it, and attach the signature.
package publish

import (
	"context"
	"errors"
	"fmt"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// Options is one release.
type Options struct {
	Target   source.Target
	Signer   signature.Signer
	Requires map[string]string
	Version  version.Version
	Address  address.Address
	// Family is the protocol family a host-neutral plugin serves; empty for
	// an older plugin, whose address names its host.
	Family         string
	MinHostVersion string
	Binaries       []artifact.Binary
	Protocol       int
}

// Publish pushes and signs one version, returning its index descriptor.
//
// If signing fails after the push, the version exists unsigned: no host will
// resolve it, and it cannot be re-pushed. Run Publish again with the same
// binaries and it signs what is there instead, as long as the content is
// identical; anything else is refused.
func Publish(ctx context.Context, o Options) (ocispec.Descriptor, error) {
	if o.Signer == nil {
		return ocispec.Descriptor{}, errors.New("publish: no signer")
	}
	if o.Protocol < 1 {
		return ocispec.Descriptor{}, errors.New("publish: protocol must be 1 or more")
	}
	if o.MinHostVersion != "" {
		if _, err := version.Parse(o.MinHostVersion); err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("min host version: %w", err)
		}
	}
	base := artifact.Config{
		Host: o.Address.Host, Kind: o.Address.Kind, Name: o.Address.Name,
		Family:  o.Family,
		Version: o.Version.String(), Protocol: o.Protocol,
		MinHostVersion: o.MinHostVersion, Requires: o.Requires,
	}
	d, err := artifact.Publish(ctx, o.Target, base, o.Binaries, nil)
	if errors.Is(err, artifact.ErrExists) {
		d, err = resume(ctx, o, base)
	}
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	idx, err := content.FetchAll(ctx, o.Target, d)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	b, err := o.Signer.Sign(ctx, idx)
	if err != nil {
		return d, fmt.Errorf("%s %s is pushed but unsigned, so nothing will resolve it; rerun publish to sign it: %w",
			o.Address, o.Version, err)
	}
	if err = signature.Attach(ctx, o.Target, d, b); err != nil {
		return d, fmt.Errorf("%s %s is pushed but its signature was not attached; rerun publish: %w",
			o.Address, o.Version, err)
	}
	return d, nil
}

// resume handles a version that already exists: it is this release only if
// publishing the same binaries again would produce the same index.
func resume(ctx context.Context, o Options, base artifact.Config) (ocispec.Descriptor, error) {
	existing, err := o.Target.Resolve(ctx, o.Version.String())
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	scratch, err := source.Memory()
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	again, err := artifact.Publish(ctx, scratch, base, o.Binaries, nil)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	if again.Digest != existing.Digest {
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s %s is %s; these binaries make %s, and a version is never replaced",
			artifact.ErrExists, o.Address, o.Version, existing.Digest, again.Digest)
	}
	return existing, nil
}
