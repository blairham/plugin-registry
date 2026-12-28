// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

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

// FragmentOptions is one fragment release.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the plugin
// blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
type FragmentOptions struct {
	Target   source.Target
	Signer   signature.Signer
	Requires artifact.FragmentRequires
	Version  version.Version
	Address  address.Address
	Files    []byte
}

// Fragment pushes and signs one fragment version, returning its manifest
// descriptor. Like Publish, a run whose signing failed is finished by running
// it again with the same content.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, published with its pack
// command. This stays for repositories that have not moved yet.
func Fragment(ctx context.Context, o FragmentOptions) (ocispec.Descriptor, error) {
	if o.Signer == nil {
		return ocispec.Descriptor{}, errors.New("publish: no signer")
	}
	if o.Address.Kind != "fragment" {
		return ocispec.Descriptor{}, fmt.Errorf("publish: %s is a %s address, not a fragment", o.Address, o.Address.Kind)
	}
	cfg := artifact.FragmentConfig{
		Name: o.Address.Name, Version: o.Version.String(), Schema: artifact.FragmentSchema, Requires: o.Requires,
	}
	d, err := artifact.PublishFragment(ctx, o.Target, cfg, o.Files, nil)
	if errors.Is(err, artifact.ErrExists) {
		d, err = resumeFragment(ctx, o, cfg)
	}
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	m, err := content.FetchAll(ctx, o.Target, d)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	b, err := o.Signer.Sign(ctx, m)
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

// resumeFragment accepts an existing version only if this content would
// produce the same manifest.
func resumeFragment(ctx context.Context, o FragmentOptions, cfg artifact.FragmentConfig) (ocispec.Descriptor, error) {
	existing, err := o.Target.Resolve(ctx, o.Version.String())
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	scratch, err := source.Memory()
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	again, err := artifact.PublishFragment(ctx, scratch, cfg, o.Files, nil)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	if again.Digest != existing.Digest {
		return ocispec.Descriptor{}, fmt.Errorf("%w: %s %s is %s; this content makes %s, and a version is never replaced",
			artifact.ErrExists, o.Address, o.Version, existing.Digest, again.Digest)
	}
	return existing, nil
}
