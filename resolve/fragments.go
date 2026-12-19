// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package resolve

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// FragmentKind is the address kind of a fragment.
const FragmentKind = index.FragmentKind

// maxFragmentRounds bounds the search for one version per fragment. Each round
// picks versions for the requirements the previous round's picks made; a graph
// that has not settled by then is reported rather than searched further.
const maxFragmentRounds = 32

var (
	// ErrFragmentConflict reports a fragment no single version of which
	// satisfies every requirement on it.
	ErrFragmentConflict = errors.New("no single version satisfies every requirement")
	// ErrFragmentCycle reports a graph that did not settle on one version per
	// fragment.
	ErrFragmentCycle = errors.New("fragment requirements did not settle")
)

// FragmentRequirement is one fragment a project uses directly.
type FragmentRequirement struct {
	Address    address.Address
	Name       string
	Constraint version.Constraint
}

// PluginNeed is one plugin a locked fragment requires. The host checks it
// against the project's own requirements; the resolver never pins it.
type PluginNeed struct {
	// Fragment is the full address of the fragment that requires it.
	Fragment string
	// Plugin is the address as the fragment wrote it, possibly short.
	Plugin     string
	Constraint string
}

// FragmentResult is what EnsureFragments and UpdateFragments did.
type FragmentResult struct {
	Changes []Change
	Plugins []PluginNeed
}

// EnsureFragments pins the fragments roots require and, transitively, the
// fragments those require, one version per address. A pin the lock already
// has is kept while every requirement on it still allows it. With frozen set it
// changes nothing: anything the lock does not already answer is lock.ErrFrozen.
func (r *Resolver) EnsureFragments(
	ctx context.Context,
	l *lock.Lock,
	roots []FragmentRequirement,
	frozen bool,
) (FragmentResult, error) {
	keep := map[string]bool{}
	for k := range l.Fragments {
		keep[k] = true
	}
	return r.fragments(ctx, l, roots, keep, frozen)
}

// UpdateFragments re-picks the highest allowed version of the fragments named
// in only (every fragment, when only is empty), keeping the others' pins where
// they still answer, and drops pins nothing requires any more.
func (r *Resolver) UpdateFragments(
	ctx context.Context,
	l *lock.Lock,
	roots []FragmentRequirement,
	only []string,
) (FragmentResult, error) {
	keep := map[string]bool{}
	if len(only) > 0 {
		for k := range l.Fragments {
			keep[k] = !slices.Contains(only, k)
		}
	}
	return r.fragments(ctx, l, roots, keep, false)
}

// Fragment returns the files the lock pins for fragment a, from the cache when
// it has them.
func (r *Resolver) Fragment(ctx context.Context, l *lock.Lock, a address.Address) (artifact.Fragment, error) {
	e, ok := l.Fragments[a.String()]
	if !ok {
		return artifact.Fragment{}, fmt.Errorf("%w: fragment %s", ErrNotLocked, a)
	}
	got, err := artifact.InstallFragment(ctx, nil, r.Cache, e.Digest)
	if err == nil || !errors.Is(err, artifact.ErrOffline) {
		return got, err
	}
	src, err := r.Open(ctx, a)
	if err != nil {
		return artifact.Fragment{}, err
	}
	return artifact.InstallFragment(ctx, src, r.Cache, e.Digest)
}

// picked is one fragment version the search chose.
type picked struct {
	addr   address.Address
	ver    version.Version
	digest digest.Digest
	cfg    artifact.FragmentConfig
}

// fragmentRun is one resolution: what it has read, so a round never reads a
// source or a config twice.
type fragmentRun struct {
	r      *Resolver
	l      *lock.Lock
	keep   map[string]bool
	srcs   map[string]source.Source
	tags   map[string][]string
	cfgs   map[digest.Digest]artifact.FragmentConfig
	frozen bool
}

func (r *Resolver) fragments(
	ctx context.Context,
	l *lock.Lock,
	roots []FragmentRequirement,
	keep map[string]bool,
	frozen bool,
) (FragmentResult, error) {
	if !frozen && r.Verifier == nil {
		return FragmentResult{}, ErrNoVerifier
	}
	run := &fragmentRun{
		r: r, l: l, keep: keep, frozen: frozen,
		srcs: map[string]source.Source{}, tags: map[string][]string{}, cfgs: map[digest.Digest]artifact.FragmentConfig{},
	}
	chosen, reqs, err := run.solve(ctx, roots)
	if err != nil {
		return FragmentResult{}, err
	}
	var res FragmentResult
	for _, k := range slices.Sorted(maps.Keys(chosen)) {
		for _, p := range slices.Sorted(maps.Keys(chosen[k].cfg.Requires.Plugins)) {
			res.Plugins = append(res.Plugins, PluginNeed{Fragment: k, Plugin: p, Constraint: chosen[k].cfg.Requires.Plugins[p]})
		}
	}
	if frozen {
		return res, run.checkFrozen(chosen, reqs)
	}
	res.Changes, err = run.commit(ctx, chosen, reqs)
	return res, err
}

// solve picks one version per fragment address until a round's picks require
// exactly what the round started from.
func (run *fragmentRun) solve(
	ctx context.Context,
	roots []FragmentRequirement,
) (map[string]picked, map[string]map[string]string, error) {
	chosen := map[string]picked{}
	for range maxFragmentRounds {
		reqs, addrs, err := requirements(roots, chosen)
		if err != nil {
			return nil, nil, err
		}
		next := map[string]picked{}
		var missing []string
		for _, k := range slices.Sorted(maps.Keys(reqs)) {
			p, err := run.pick(ctx, addrs[k], reqs[k])
			if errors.Is(err, lock.ErrFrozen) {
				missing = append(missing, k)
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", k, err)
			}
			next[k] = p
		}
		if len(missing) > 0 {
			return nil, nil, fmt.Errorf(
				"%w: fragments not pinned at a version every requirement allows: %s "+
					"(run init without --locked, and commit the lock)",
				lock.ErrFrozen, strings.Join(missing, ", "),
			)
		}
		if samePicks(chosen, next) {
			return next, reqs, nil
		}
		chosen = next
	}
	return nil, nil, fmt.Errorf("%w after %d rounds", ErrFragmentCycle, maxFragmentRounds)
}

// requirements are the constraints on each fragment address, keyed by
// requirement ("<requirer>#<name>"): the roots, and what each chosen fragment
// requires.
func requirements(
	roots []FragmentRequirement,
	chosen map[string]picked,
) (map[string]map[string]string, map[string]address.Address, error) {
	reqs := map[string]map[string]string{}
	addrs := map[string]address.Address{}
	add := func(a address.Address, by, c string) error {
		if a.Kind != FragmentKind {
			return fmt.Errorf("%s (required by %s) is a %s, not a %s", a, by, a.Kind, FragmentKind)
		}
		k := a.String()
		if reqs[k] == nil {
			reqs[k] = map[string]string{}
		}
		if _, dup := reqs[k][by]; dup {
			return fmt.Errorf("%s is required twice as %s", k, by)
		}
		reqs[k][by] = c
		addrs[k] = a
		return nil
	}
	for _, q := range roots {
		if q.Name == "" {
			return nil, nil, fmt.Errorf("%s: a project's fragment needs an instance name", q.Address)
		}
		if err := add(q.Address, lock.ProjectRequirer+"#"+q.Name, q.Constraint.String()); err != nil {
			return nil, nil, err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(chosen)) {
		p := chosen[k]
		deps := p.cfg.Requires.Fragments
		for _, n := range slices.Sorted(maps.Keys(deps)) {
			a, err := address.Parse(deps[n].From, address.Defaults{Registry: p.addr.Registry, Namespace: p.addr.Namespace})
			if err != nil {
				return nil, nil, fmt.Errorf("%s requires %s: %w", k, n, err)
			}
			if err := add(a, k+"#"+n, deps[n].Version); err != nil {
				return nil, nil, err
			}
		}
	}
	return reqs, addrs, nil
}

// pick chooses a's version: its pin when the run keeps pins and every
// requirement allows it, otherwise the highest version every requirement
// allows. Frozen, it never chooses anything but the pin.
func (run *fragmentRun) pick(ctx context.Context, a address.Address, by map[string]string) (picked, error) {
	cons := make([]version.Constraint, 0, len(by))
	for _, b := range slices.Sorted(maps.Keys(by)) {
		c, err := version.ParseConstraint(by[b])
		if err != nil {
			return picked{}, fmt.Errorf("required by %s: %w", b, err)
		}
		cons = append(cons, c)
	}
	allows := func(v version.Version) bool {
		for _, c := range cons {
			if !c.Allows(v) {
				return false
			}
		}
		return true
	}
	k := a.String()
	if e, ok := run.l.Fragments[k]; ok && (run.keep[k] || run.frozen) {
		v, err := version.Parse(e.Version)
		if err != nil {
			return picked{}, err
		}
		if allows(v) {
			cfg, err := run.config(ctx, a, e.Digest)
			if err != nil {
				return picked{}, err
			}
			return picked{addr: a, ver: v, digest: e.Digest, cfg: cfg}, nil
		}
	}
	if run.frozen {
		return picked{}, lock.ErrFrozen
	}
	return run.pickNew(ctx, a, by, cons[0], allows)
}

func (run *fragmentRun) pickNew(
	ctx context.Context,
	a address.Address,
	by map[string]string,
	first version.Constraint,
	allows func(version.Version) bool,
) (picked, error) {
	src, err := run.source(ctx, a)
	if err != nil {
		return picked{}, err
	}
	k := a.String()
	tags, ok := run.tags[k]
	if !ok {
		if tags, err = source.Tags(ctx, src); err != nil {
			return picked{}, fmt.Errorf("listing versions: %w", err)
		}
		run.tags[k] = tags
	}
	var yanked []string
	v, err := version.Select(tags, first, func(v version.Version) bool {
		if adv, ok := run.r.advise(a, v); ok && adv.Yanked != "" {
			yanked = append(yanked, v.String()+" (yanked: "+adv.Yanked+")")
			return false
		}
		return allows(v)
	})
	if err != nil {
		return picked{}, conflict(by, yanked)
	}
	d, err := run.digestOf(ctx, src, a, v)
	if err != nil {
		return picked{}, err
	}
	cfg, err := run.config(ctx, a, d)
	if err != nil {
		return picked{}, err
	}
	if cfg.Name != a.Name || cfg.Version != v.String() {
		return picked{}, fmt.Errorf("%w: %s %s describes itself as %s %s",
			artifact.ErrNotFragment, k, v, cfg.Name, cfg.Version)
	}
	return picked{addr: a, ver: v, digest: d, cfg: cfg}, nil
}

// conflict is the error for a fragment no version of which every requirement
// allows: it names each requirement, and the yanked versions it skipped.
func conflict(by map[string]string, yanked []string) error {
	reasons := make([]string, 0, len(by))
	for _, b := range slices.Sorted(maps.Keys(by)) {
		reasons = append(reasons, b+" wants "+by[b])
	}
	msg := strings.Join(reasons, ", ")
	if len(yanked) > 0 {
		msg += "; skipped " + strings.Join(yanked, ", ")
	}
	return fmt.Errorf("%w: %s", ErrFragmentConflict, msg)
}

// digestOf resolves version v of a to its manifest digest, refusing a tag that
// moved under the lock's pin or disagrees with the index.
func (run *fragmentRun) digestOf(
	ctx context.Context,
	src source.Source,
	a address.Address,
	v version.Version,
) (digest.Digest, error) {
	k := a.String()
	d, err := artifact.ResolveFragment(ctx, src, v.String())
	if err != nil {
		return "", fmt.Errorf("%s: %w", v, err)
	}
	if e, had := run.l.Fragments[k]; had && e.Version == v.String() && e.Digest != d {
		return "", fmt.Errorf("%w: %s %s was pinned to %s and now names %s; nothing was changed",
			ErrTagMoved, k, v, e.Digest, d)
	}
	if adv, known := run.r.advise(a, v); known && adv.Digest != d {
		return "", fmt.Errorf("%w: %s %s is %s in the registry and %s in the index; nothing was changed",
			ErrIndexMismatch, k, v, d, adv.Digest)
	}
	return d, nil
}

// config reads fragment manifest d's config, from the cache when it can.
func (run *fragmentRun) config(
	ctx context.Context,
	a address.Address,
	d digest.Digest,
) (artifact.FragmentConfig, error) {
	if cfg, ok := run.cfgs[d]; ok {
		return cfg, nil
	}
	cfg, err := artifact.FragmentConfigOf(ctx, nil, run.r.Cache, d)
	if errors.Is(err, artifact.ErrOffline) {
		src, serr := run.source(ctx, a)
		if serr != nil {
			return artifact.FragmentConfig{}, serr
		}
		cfg, err = artifact.FragmentConfigOf(ctx, src, run.r.Cache, d)
	}
	if err != nil {
		return artifact.FragmentConfig{}, err
	}
	run.cfgs[d] = cfg
	return cfg, nil
}

func (run *fragmentRun) source(ctx context.Context, a address.Address) (source.Source, error) {
	k := a.String()
	if s, ok := run.srcs[k]; ok {
		return s, nil
	}
	s, err := run.r.Open(ctx, a)
	if err != nil {
		return nil, err
	}
	run.srcs[k] = s
	return s, nil
}

// checkFrozen fails when the lock does not already say exactly what was
// resolved: every pin, and every requirement recorded on it.
func (run *fragmentRun) checkFrozen(chosen map[string]picked, reqs map[string]map[string]string) error {
	var stale []string
	for _, k := range slices.Sorted(maps.Keys(chosen)) {
		if !maps.Equal(run.l.Fragments[k].RequiredBy, reqs[k]) {
			stale = append(stale, k+" (its requirements changed)")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(run.l.Fragments)) {
		if _, ok := chosen[k]; !ok {
			stale = append(stale, k+" (no longer required)")
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf(
			"%w: %s (run init without --locked, and commit the lock)",
			lock.ErrFrozen,
			strings.Join(stale, ", "),
		)
	}
	return nil
}

// commit verifies every new pin and replaces the lock's fragments with the
// resolved set.
func (run *fragmentRun) commit(
	ctx context.Context,
	chosen map[string]picked,
	reqs map[string]map[string]string,
) ([]Change, error) {
	next := map[string]lock.FragmentEntry{}
	var changes []Change
	for _, k := range slices.Sorted(maps.Keys(chosen)) {
		p := chosen[k]
		old, had := run.l.Fragments[k]
		e := lock.FragmentEntry{Version: p.ver.String(), Digest: p.digest, RequiredBy: reqs[k], Signer: old.Signer}
		if !had || old.Digest != p.digest {
			src, err := run.source(ctx, p.addr)
			if err != nil {
				return nil, err
			}
			if e.Signer, err = run.r.Verifier.Verify(ctx, src, p.addr, p.ver, p.digest); err != nil {
				return nil, fmt.Errorf("%s: verifying %s: %w", k, p.ver, err)
			}
			adv, _ := run.r.advise(p.addr, p.ver)
			c := Change{Address: k, To: e.Version, Notice: adv.Deprecated}
			if had {
				c.From = old.Version
				c.SignerChanged = old.Signer != e.Signer
			}
			changes = append(changes, c)
		}
		next[k] = e
	}
	for _, k := range slices.Sorted(maps.Keys(run.l.Fragments)) {
		if _, ok := next[k]; !ok {
			changes = append(changes, Change{Address: k, From: run.l.Fragments[k].Version})
		}
	}
	run.l.Fragments = next
	if len(next) == 0 {
		run.l.Fragments = nil
	}
	return changes, nil
}

func samePicks(a, b map[string]picked) bool {
	if len(a) != len(b) {
		return false
	}
	for k, p := range a {
		if q, ok := b[k]; !ok || q.digest != p.digest {
			return false
		}
	}
	return true
}
