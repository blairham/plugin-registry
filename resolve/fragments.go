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

// maxFragmentTries bounds the search: how many fragment versions it tries
// before giving up on a graph. Real graphs settle in a handful; the bound is
// for a pathological one, which is reported rather than searched forever.
const maxFragmentTries = 10000

var (
	// ErrFragmentConflict reports a fragment no single version of which
	// satisfies every requirement on it, whatever versions its requirers take.
	ErrFragmentConflict = errors.New("no single version satisfies every requirement")
	// ErrFragmentSearch reports a graph the search gave up on.
	ErrFragmentSearch = errors.New("gave up searching for fragment versions")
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

// fragmentRun is one resolution: what it has read, so the search never reads a
// source, a tag list or a config twice, and the first conflict it met.
type fragmentRun struct {
	r        *Resolver
	l        *lock.Lock
	keep     map[string]bool
	srcs     map[string]source.Source
	tags     map[string][]string
	cfgs     map[digest.Digest]artifact.FragmentConfig
	conflict error
	tries    int
	frozen   bool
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

// solve finds one version per fragment address that every requirement on it
// allows, the requirements of the chosen versions included.
func (run *fragmentRun) solve(
	ctx context.Context,
	roots []FragmentRequirement,
) (map[string]picked, map[string]map[string]string, error) {
	chosen := map[string]picked{}
	ok, err := run.search(ctx, roots, chosen)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		if run.frozen {
			return nil, nil, fmt.Errorf("%w: %w (run init without --locked, and commit the lock)",
				lock.ErrFrozen, run.conflict)
		}
		return nil, nil, run.conflict
	}
	reqs, _, err := requirements(roots, chosen)
	return chosen, reqs, err
}

// search extends chosen by one fragment at a time, depth first: the pin when
// the run keeps it, then every other version the requirements allow, newest
// first. A choice whose requirements rule out an earlier choice is undone and
// the next version tried, so the answer is found whenever one exists. It
// reports false, with run.conflict set, when there is none; an error is a
// failure to read or verify, which no other choice would mend.
func (run *fragmentRun) search(
	ctx context.Context,
	roots []FragmentRequirement,
	chosen map[string]picked,
) (bool, error) {
	reqs, addrs, err := requirements(roots, chosen)
	if err != nil {
		return false, err
	}
	next, consistent, err := run.frontier(reqs, chosen)
	if err != nil || !consistent {
		return false, err
	}
	if next == "" {
		return true, nil
	}
	pin, pinned, err := run.pinCandidate(addrs[next], reqs[next])
	if err != nil {
		return false, err
	}
	if pinned != "" {
		if ok, terr := run.try(ctx, roots, chosen, next, []candidate{pin}); terr != nil || ok {
			return ok, terr
		}
	}
	if run.frozen {
		if pinned == "" {
			run.noteConflict(next, reqs[next], nil)
		}
		return false, nil
	}
	// The pin is not enough: only now is the registry read.
	rest, err := run.registryCandidates(ctx, addrs[next], reqs[next], pinned)
	if err != nil {
		return false, err
	}
	return run.try(ctx, roots, chosen, next, rest)
}

// frontier checks that every chosen version still answers every requirement
// on it (noting the conflict when one does not), and returns the next address
// to choose for, in address order: "" when every required address is chosen.
func (run *fragmentRun) frontier(
	reqs map[string]map[string]string,
	chosen map[string]picked,
) (next string, consistent bool, err error) {
	for _, k := range slices.Sorted(maps.Keys(chosen)) {
		ok, aerr := allowedBy(reqs[k], chosen[k].ver)
		if aerr != nil {
			return "", false, aerr
		}
		if !ok {
			run.noteConflict(k, reqs[k], nil)
			return "", false, nil
		}
	}
	for _, k := range slices.Sorted(maps.Keys(reqs)) {
		if _, done := chosen[k]; !done {
			return k, true, nil
		}
	}
	return "", true, nil
}

// try chooses each candidate for k in turn and searches on from it, undoing
// the choice when nothing answers below it.
func (run *fragmentRun) try(
	ctx context.Context,
	roots []FragmentRequirement,
	chosen map[string]picked,
	k string,
	cands []candidate,
) (bool, error) {
	for _, c := range cands {
		run.tries++
		if run.tries > maxFragmentTries {
			return false, fmt.Errorf("%w after trying %d versions", ErrFragmentSearch, maxFragmentTries)
		}
		p, err := c.load(ctx)
		if err != nil {
			return false, fmt.Errorf("%s: %w", k, err)
		}
		chosen[k] = p
		ok, err := run.search(ctx, roots, chosen)
		if err != nil || ok {
			return ok, err
		}
		delete(chosen, k)
	}
	return false, nil
}

// noteConflict records the first conflict the search meets: it is the one on
// the newest versions, so the most useful to report when nothing answers.
func (run *fragmentRun) noteConflict(k string, by map[string]string, yanked []string) {
	if run.conflict == nil {
		run.conflict = fmt.Errorf("%s: %w", k, conflict(by, yanked))
	}
}

// allowedBy reports whether every requirement in by allows v.
func allowedBy(by map[string]string, v version.Version) (bool, error) {
	for _, b := range slices.Sorted(maps.Keys(by)) {
		c, err := version.ParseConstraint(by[b])
		if err != nil {
			return false, fmt.Errorf("required by %s: %w", b, err)
		}
		if !c.Allows(v) {
			return false, nil
		}
	}
	return true, nil
}

// candidate is one version the search may try, read only when it is tried.
type candidate struct {
	load func(context.Context) (picked, error)
}

// pinCandidate is a's pin, and its version, when the run keeps pins (or is
// frozen) and every requirement allows it; "" when there is none to try.
func (run *fragmentRun) pinCandidate(a address.Address, by map[string]string) (candidate, string, error) {
	k := a.String()
	e, ok := run.l.Fragments[k]
	if !ok || (!run.keep[k] && !run.frozen) {
		return candidate{}, "", nil
	}
	v, err := version.Parse(e.Version)
	if err != nil {
		return candidate{}, "", err
	}
	if ok, err := allowedBy(by, v); err != nil || !ok {
		return candidate{}, "", err
	}
	return candidate{load: func(ctx context.Context) (picked, error) {
		cfg, err := run.config(ctx, a, e.Digest)
		return picked{addr: a, ver: v, digest: e.Digest, cfg: cfg}, err
	}}, e.Version, nil
}

// registryCandidates are the versions of a the registry lists that every
// requirement allows, newest first, skipping pin and yanked versions.
func (run *fragmentRun) registryCandidates(
	ctx context.Context,
	a address.Address,
	by map[string]string,
	pin string,
) ([]candidate, error) {
	var out []candidate
	k := a.String()
	src, err := run.source(ctx, a)
	if err != nil {
		return nil, err
	}
	tags, ok := run.tags[k]
	if !ok {
		if tags, err = source.Tags(ctx, src); err != nil {
			return nil, fmt.Errorf("%s: listing versions: %w", k, err)
		}
		run.tags[k] = tags
	}
	var vs []version.Version
	var yanked []string
	for _, t := range tags {
		v, perr := version.Parse(t)
		if perr != nil || t == pin {
			continue
		}
		if ok, aerr := allowedBy(by, v); aerr != nil || !ok {
			if aerr != nil {
				return nil, aerr
			}
			continue
		}
		if adv, known := run.r.advise(a, v); known && adv.Yanked != "" {
			yanked = append(yanked, t+" (yanked: "+adv.Yanked+")")
			continue
		}
		vs = append(vs, v)
	}
	slices.SortFunc(vs, func(x, y version.Version) int { return y.Compare(x) })
	for _, v := range vs {
		out = append(out, candidate{load: func(ctx context.Context) (picked, error) {
			return run.loadVersion(ctx, src, a, v)
		}})
	}
	if len(out) == 0 && pin == "" {
		run.noteConflict(k, by, yanked)
	}
	return out, nil
}

// loadVersion reads version v of a from the registry: its digest, checked
// against the lock and the index, and its config.
func (run *fragmentRun) loadVersion(
	ctx context.Context,
	src source.Source,
	a address.Address,
	v version.Version,
) (picked, error) {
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
			artifact.ErrNotFragment, a, v, cfg.Name, cfg.Version)
	}
	return picked{addr: a, ver: v, digest: d, cfg: cfg}, nil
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
				c.SignerChanged = !old.Signer.SameAs(e.Signer)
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
