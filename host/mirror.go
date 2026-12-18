// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"oras.land/oras-go/v2"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
)

// Mirror writes everything the lock pins, for every platform it covers, to an
// OCI layout at dir, with each version's signatures and each namespace's
// index when it can be read. Pointing a mirror at the layout then resolves
// with no network. It returns the addresses it copied.
func (h *Host) Mirror(ctx context.Context, dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	l, err := h.Lock()
	if err != nil {
		return nil, err
	}
	if len(l.Plugins) == 0 {
		return nil, errors.New("the lock pins nothing: run init first")
	}
	var copied []string
	namespaces := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(l.Plugins)) {
		e := l.Plugins[k]
		a, perr := address.Parse(k, address.Defaults{})
		if perr != nil {
			return nil, perr
		}
		namespaces[a.Namespace] = true
		src, oerr := h.open(ctx, a)
		if oerr != nil {
			return nil, oerr
		}
		dst, oerr := source.Open(ctx, source.LayoutScheme+abs, a.Repository(), source.Options{})
		if oerr != nil {
			return nil, oerr
		}
		// By the pinned digest, not the tag: a moved tag cannot put anything
		// into the mirror.
		if _, cerr := oras.Copy(ctx, src, string(e.Digest), dst, e.Version, oras.DefaultCopyOptions); cerr != nil {
			return nil, fmt.Errorf("%s %s: %w", k, e.Version, cerr)
		}
		sig := signature.Tag(e.Digest)
		if _, cerr := oras.Copy(ctx, src, sig, dst, sig, oras.DefaultCopyOptions); cerr != nil {
			return nil, fmt.Errorf("%s %s signatures: %w", k, e.Version, cerr)
		}
		copied = append(copied, k+" "+e.Version)
	}
	for _, ns := range slices.Sorted(maps.Keys(namespaces)) {
		if err = h.mirrorIndex(ctx, abs, ns); err != nil {
			h.notice("%s: plugin index for %s not mirrored: %v\n", h.Name, ns, err)
		}
	}
	return copied, nil
}

func (h *Host) mirrorIndex(ctx context.Context, dir, namespace string) error {
	a := address.Address{Registry: address.DefaultRegistry, Namespace: namespace, Name: index.Name}
	src, err := source.Open(ctx, h.location(a), index.Repository(namespace), source.Options{})
	if err != nil {
		return err
	}
	dst, err := source.Open(ctx, source.LayoutScheme+dir, index.Repository(namespace), source.Options{})
	if err != nil {
		return err
	}
	d, err := oras.Copy(ctx, src, index.Tag, dst, index.Tag, oras.DefaultCopyOptions)
	if err != nil {
		return err
	}
	sig := signature.Tag(digest.Digest(d.Digest))
	_, err = oras.Copy(ctx, src, sig, dst, sig, oras.DefaultCopyOptions)
	return err
}
