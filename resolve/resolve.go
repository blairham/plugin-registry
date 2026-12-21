// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package resolve turns what a project requires into what its lock pins, and
// a pin into a runnable binary.
//
//   - Ensure pins every requirement the lock lacks (auto-resolve, or init).
//     In frozen mode it pins nothing and reports what is missing instead.
//   - Update moves pins within their constraints and reports what moved.
//   - Install returns the cached binary for a pin, fetching only what the
//     cache lacks, and nothing at all for a plugin installed before.
//
// A version already in the lock whose tag now names a different index is a
// moved tag, and an error: the resolver never takes the new content silently.
// Every newly pinned version must pass the Verifier; there is no way to skip it.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

var (
	// ErrTagMoved reports a version whose tag names a different index than
	// the one the lock pinned.
	ErrTagMoved = errors.New("tag moved")
	// ErrNotLocked reports an Install of a plugin the lock does not pin.
	ErrNotLocked = errors.New("not in the lock")
	// ErrNoVerifier reports a Resolver built without signature verification.
	ErrNoVerifier = errors.New("no signature verifier configured")
)

// Requirement is one entry of a host config's requires block.
type Requirement struct {
	Address    address.Address
	Constraint version.Constraint
}

// Verifier checks the signature on a version's index and returns the identity
// that signed it. It must refuse anything it cannot verify.
type Verifier interface {
	Verify(
		ctx context.Context,
		src source.Source,
		a address.Address,
		v version.Version,
		index digest.Digest,
	) (lock.Signer, error)
}

// Resolver resolves requirements against sources.
type Resolver struct {
	// Open returns the source for an address; it is where mirrors and
	// credentials are applied.
	Open     func(ctx context.Context, a address.Address) (source.Source, error)
	Verifier Verifier
	// Advisor, when set, is the index. A version it marks yanked is never
	// chosen, a deprecated one is chosen with a notice, and a version it knows
	// must have the digest it records. When it is nil, or does not know a
	// version, resolution is unchanged.
	Advisor Advisor
	Cache   cache.Cache
}

// Advisor is what the resolver asks the index; *index.Document is one.
type Advisor interface {
	Release(a address.Address, v version.Version) (index.Release, bool)
}

// ErrIndexMismatch reports a version whose index digest differs from the one
// the plugin index records for it.
var ErrIndexMismatch = errors.New("digest differs from the plugin index")

// Change is one pin that Ensure or Update added, moved or (for fragments)
// removed.
type Change struct {
	Address  string
	From, To string // From is empty for a new pin, To for a removed one
	// Notice is the index's deprecation message for the new version, if any.
	Notice        string
	SignerChanged bool
}

func (c Change) String() string {
	if c.To == "" {
		return c.Address + " " + c.From + " removed"
	}
	s := c.Address + " " + c.To
	if c.From != "" {
		s = c.Address + " " + c.From + " -> " + c.To
	}
	if c.SignerChanged {
		s += " (SIGNER CHANGED)"
	}
	if c.Notice != "" {
		s += " (deprecated: " + c.Notice + ")"
	}
	return s
}

// Ensure pins every requirement that l lacks, or pins for fewer platforms than
// l covers, or pins under a different constraint. Pins that already answer
// their requirement are left alone. With frozen set it changes nothing and
// returns lock.ErrFrozen naming what is missing.
func (r *Resolver) Ensure(ctx context.Context, l *lock.Lock, reqs []Requirement, frozen bool) ([]Change, error) {
	var todo []Requirement
	var stale []string
	for _, q := range reqs {
		e, ok := l.Plugins[q.Address.String()]
		if ok && e.Constraint == q.Constraint.String() && covers(e, l.Platforms) {
			continue
		}
		todo = append(todo, q)
		switch {
		case !ok:
			stale = append(stale, q.Address.String())
		case e.Constraint != q.Constraint.String():
			stale = append(stale, fmt.Sprintf("%s (lock has %q, config asks for %q)", q.Address, e.Constraint, q.Constraint))
		default:
			stale = append(stale, q.Address.String()+" (missing a platform)")
		}
	}
	if frozen && len(todo) > 0 {
		slices.Sort(stale)
		return nil, fmt.Errorf(
			"%w: not pinned: %s (run init without --locked, and commit the lock)",
			lock.ErrFrozen,
			strings.Join(stale, ", "),
		)
	}
	return r.resolve(ctx, l, todo)
}

// Update re-resolves the requirements named in only (all of them when only is
// empty) to the highest version their constraints allow, and returns what moved.
func (r *Resolver) Update(ctx context.Context, l *lock.Lock, reqs []Requirement, only []string) ([]Change, error) {
	var todo []Requirement
	for _, q := range reqs {
		if len(only) == 0 || slices.Contains(only, q.Address.String()) {
			todo = append(todo, q)
		}
	}
	changes, err := r.resolve(ctx, l, todo)
	if err != nil {
		return nil, err
	}
	// Drop pins nothing requires any more.
	keep := map[string]bool{}
	for _, q := range reqs {
		keep[q.Address.String()] = true
	}
	for a := range l.Plugins {
		if !keep[a] {
			delete(l.Plugins, a)
		}
	}
	return changes, nil
}

func (r *Resolver) resolve(ctx context.Context, l *lock.Lock, reqs []Requirement) ([]Change, error) {
	if r.Verifier == nil {
		return nil, ErrNoVerifier
	}
	if len(l.Platforms) == 0 {
		return nil, errors.New("the lock covers no platforms")
	}
	var changes []Change
	for _, q := range reqs {
		c, changed, err := r.resolveOne(ctx, l, q)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", q.Address, err)
		}
		if changed {
			changes = append(changes, c)
		}
	}
	return changes, nil
}

// pick returns the highest version q allows that the index has not yanked and
// that is published for every platform l covers, its index, and what the
// plugin index says about it.
func (r *Resolver) pick(
	ctx context.Context,
	src source.Source,
	l *lock.Lock,
	q Requirement,
) (version.Version, artifact.Index, index.Release, error) {
	tags, err := source.Tags(ctx, src)
	if err != nil {
		return version.Version{}, artifact.Index{}, index.Release{}, fmt.Errorf("listing versions: %w", err)
	}
	inspected := map[string]artifact.Index{}
	var inspectErr error
	var yanked []string
	v, err := version.Select(tags, q.Constraint, func(v version.Version) bool {
		if adv, ok := r.advise(q.Address, v); ok && adv.Yanked != "" {
			yanked = append(yanked, v.String()+" (yanked: "+adv.Yanked+")")
			return false
		}
		idx, ierr := artifact.Inspect(ctx, src, v.String())
		if ierr != nil {
			inspectErr = ierr
			return false
		}
		inspected[v.String()] = idx
		return hasAll(idx, l.Platforms)
	})
	switch {
	case err != nil && inspectErr != nil:
		return version.Version{}, artifact.Index{}, index.Release{}, fmt.Errorf("%w (last error: %w)", err, inspectErr)
	case err != nil && len(yanked) > 0:
		return version.Version{}, artifact.Index{}, index.Release{}, fmt.Errorf(
			"%w: skipped %s", err, strings.Join(yanked, ", "),
		)
	case err != nil:
		return version.Version{}, artifact.Index{}, index.Release{}, fmt.Errorf(
			"%w for every platform the lock covers (%s)", err, strings.Join(l.Platforms, ", "),
		)
	}
	idx := inspected[v.String()]
	adv, known := r.advise(q.Address, v)
	if known && adv.Digest != idx.Digest {
		return version.Version{}, artifact.Index{}, index.Release{}, fmt.Errorf(
			"%w: %s %s is %s in the registry and %s in the index; nothing was changed",
			ErrIndexMismatch, q.Address, v, idx.Digest, adv.Digest,
		)
	}
	return v, idx, adv, nil
}

func (r *Resolver) advise(a address.Address, v version.Version) (index.Release, bool) {
	if r.Advisor == nil {
		return index.Release{}, false
	}
	return r.Advisor.Release(a, v)
}

// resolveOne pins q in l and reports whether the pin changed.
func (r *Resolver) resolveOne(ctx context.Context, l *lock.Lock, q Requirement) (Change, bool, error) {
	src, err := r.Open(ctx, q.Address)
	if err != nil {
		return Change{}, false, err
	}
	v, idx, adv, err := r.pick(ctx, src, l, q)
	if err != nil {
		return Change{}, false, err
	}

	key := q.Address.String()
	old, had := l.Plugins[key]
	if had && old.Version == v.String() && old.Digest != idx.Digest {
		return Change{}, false, fmt.Errorf("%w: %s %s was pinned to %s and now names %s; nothing was changed",
			ErrTagMoved, key, v, old.Digest, idx.Digest)
	}

	signer, err := r.Verifier.Verify(ctx, src, q.Address, v, idx.Digest)
	if err != nil {
		return Change{}, false, fmt.Errorf("verifying %s: %w", v, err)
	}

	e := lock.Entry{
		Version:    v.String(),
		Constraint: q.Constraint.String(),
		Digest:     idx.Digest,
		Platforms:  map[string]string{},
		Signer:     signer,
	}
	for _, p := range l.Platforms {
		e.Platforms[p] = idx.Platforms[p].String()
	}
	l.Plugins[key] = e

	if had && old.Version == e.Version && old.Signer == e.Signer && old.Digest == e.Digest &&
		len(old.Platforms) == len(e.Platforms) {
		return Change{}, false, nil
	}
	c := Change{Address: key, To: e.Version, Notice: adv.Deprecated}
	if had {
		c.From = old.Version
		c.SignerChanged = !old.Signer.SameAs(e.Signer)
	}
	return c, true, nil
}

// Install returns the binary the lock pins for a on platform p. It opens a's
// source only if the cache lacks something, so an installed plugin installs
// again offline.
func (r *Resolver) Install(
	ctx context.Context,
	l *lock.Lock,
	a address.Address,
	p artifact.Platform,
) (artifact.Installed, error) {
	e, ok := l.Plugins[a.String()]
	if !ok {
		return artifact.Installed{}, fmt.Errorf("%w: %s", ErrNotLocked, a)
	}
	md, ok := e.Platforms[p.String()]
	if !ok {
		return artifact.Installed{}, fmt.Errorf("%w: %s is not pinned for %s", artifact.ErrPlatform, a, p)
	}
	m, err := digest.Parse(md)
	if err != nil {
		return artifact.Installed{}, err
	}
	got, err := artifact.Install(ctx, nil, r.Cache, m, p)
	if err == nil || !errors.Is(err, artifact.ErrOffline) {
		return got, err
	}
	src, err := r.Open(ctx, a)
	if err != nil {
		return artifact.Installed{}, err
	}
	return artifact.Install(ctx, src, r.Cache, m, p)
}

func covers(e lock.Entry, platforms []string) bool {
	for _, p := range platforms {
		if _, ok := e.Platforms[p]; !ok {
			return false
		}
	}
	return true
}

func hasAll(idx artifact.Index, platforms []string) bool {
	for _, p := range platforms {
		if _, ok := idx.Platforms[p]; !ok {
			return false
		}
	}
	return true
}
