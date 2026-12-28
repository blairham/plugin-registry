// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/resolve"
	"github.com/blairham/plugin-registry/version"
)

// ErrFragmentPlugins reports plugins a project's fragments need that the
// project does not require, or pins at a version a fragment does not allow.
var ErrFragmentPlugins = errors.New("fragments need plugins the project does not provide")

// FragmentUse is one fragment a project uses directly, as its config says it.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the plugin
// blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
type FragmentUse struct {
	// Name is the instance name.
	Name string
	// From is the fragment's address, short or full.
	From string
	// Version is a constraint.
	Version string
}

// EnsureFragments pins the fragments uses require, transitively, and writes
// the lock if anything changed; frozen, it changes nothing and fails if the
// lock does not already answer. Then it checks that the project requires every
// plugin those fragments need, at a pinned version each fragment allows: a
// fragment never adds a plugin to the lock.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the plugin
// blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
func (h *Host) EnsureFragments(ctx context.Context, uses []FragmentUse) (resolve.FragmentResult, error) {
	return h.changeFragments(ctx, uses,
		func(r *resolve.Resolver, l *lock.Lock, roots []resolve.FragmentRequirement) (resolve.FragmentResult, error) {
			return r.EnsureFragments(ctx, l, roots, h.IsFrozen())
		})
}

// UpdateFragments moves fragment pins to the highest versions their
// requirements allow (only the named fragments, when any are given), and
// writes the lock.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the plugin
// blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
func (h *Host) UpdateFragments(
	ctx context.Context,
	uses []FragmentUse,
	only ...string,
) (resolve.FragmentResult, error) {
	if h.IsFrozen() {
		return resolve.FragmentResult{}, fmt.Errorf("%w: update changes the lock", lock.ErrFrozen)
	}
	full := make([]string, 0, len(only))
	for _, s := range only {
		a, err := h.Parse(s)
		if err != nil {
			return resolve.FragmentResult{}, err
		}
		full = append(full, a.String())
	}
	return h.changeFragments(ctx, uses,
		func(r *resolve.Resolver, l *lock.Lock, roots []resolve.FragmentRequirement) (resolve.FragmentResult, error) {
			return r.UpdateFragments(ctx, l, roots, full)
		})
}

// Fragment returns the files the lock pins for the fragment at addr, fetching
// them only if the cache lacks them.
//
// Deprecated: fragments moved to github.com/blairham/stack-fragments, resolved through the plugin
// blairham/stack/fragment-resolver/default. This stays for hosts that have not moved yet.
func (h *Host) Fragment(ctx context.Context, addr string) (artifact.Fragment, error) {
	a, err := h.Parse(addr)
	if err != nil {
		return artifact.Fragment{}, err
	}
	l, err := h.Lock()
	if err != nil {
		return artifact.Fragment{}, err
	}
	r, err := h.Resolver()
	if err != nil {
		return artifact.Fragment{}, err
	}
	return r.Fragment(ctx, l, a)
}

func (h *Host) fragmentRoots(uses []FragmentUse) ([]resolve.FragmentRequirement, error) {
	out := make([]resolve.FragmentRequirement, 0, len(uses))
	seen := map[string]bool{}
	for _, u := range uses {
		if seen[u.Name] {
			return nil, fmt.Errorf("fragment instance %q is defined twice", u.Name)
		}
		seen[u.Name] = true
		a, err := h.Parse(u.From)
		if err != nil {
			return nil, fmt.Errorf("fragment %s: %w", u.Name, err)
		}
		c, err := version.ParseConstraint(u.Version)
		if err != nil {
			return nil, fmt.Errorf("fragment %s: %w", u.Name, err)
		}
		out = append(out, resolve.FragmentRequirement{Name: u.Name, Address: a, Constraint: c})
	}
	return out, nil
}

func (h *Host) changeFragments(
	ctx context.Context,
	uses []FragmentUse,
	fn func(*resolve.Resolver, *lock.Lock, []resolve.FragmentRequirement) (resolve.FragmentResult, error),
) (resolve.FragmentResult, error) {
	roots, err := h.fragmentRoots(uses)
	if err != nil {
		return resolve.FragmentResult{}, err
	}
	r, err := h.Resolver()
	if err != nil {
		return resolve.FragmentResult{}, err
	}
	r.Advisor = &lazyAdvisor{ctx: ctx, h: h, docs: map[string]*index.Document{}}
	var res resolve.FragmentResult
	var after *lock.Lock
	err = lock.Update(ctx, h.LockPath, func(l *lock.Lock) error {
		var ferr error
		res, ferr = fn(r, l, roots)
		after = l
		return ferr
	})
	if err != nil {
		return resolve.FragmentResult{}, err
	}
	if rerr := h.recordLock(ctx); rerr != nil {
		h.notice("%s: could not record %s for cache prune: %v\n", h.Name, h.LockPath, rerr)
	}
	// Resolving read each fragment's manifest and config; fetch its files too,
	// so a pinned project renders offline from here on.
	for _, k := range slices.Sorted(maps.Keys(after.Fragments)) {
		a, perr := address.Parse(k, address.Defaults{})
		if perr != nil {
			return res, perr
		}
		if _, ferr := r.Fragment(ctx, after, a); ferr != nil {
			return res, fmt.Errorf("fetching %s: %w", k, ferr)
		}
	}
	return res, h.checkFragmentPlugins(after, res.Plugins)
}

// checkFragmentPlugins reports, in one error, every plugin need the project
// does not meet. A short plugin address is completed with this host's
// defaults, the namespace its own plugins are published under.
func (h *Host) checkFragmentPlugins(l *lock.Lock, needs []resolve.PluginNeed) error {
	reqs, err := h.requirements()
	if err != nil {
		return err
	}
	required := map[string]bool{}
	for _, q := range reqs {
		required[q.Address.String()] = true
	}
	problems := map[string]bool{}
	for _, n := range needs {
		a, err := h.Parse(n.Plugin)
		if err != nil {
			problems[fmt.Sprintf("%s requires plugin %q: %v", n.Fragment, n.Plugin, err)] = true
			continue
		}
		c, err := version.ParseConstraint(n.Constraint)
		if err != nil {
			problems[fmt.Sprintf("%s requires %s: %v", n.Fragment, a, err)] = true
			continue
		}
		if !required[a.String()] {
			problems[fmt.Sprintf("add %s %q to the project's requirements (%s needs it)", a, n.Constraint, n.Fragment)] = true
			continue
		}
		e, ok := l.Plugins[a.String()]
		if !ok {
			continue // required but not pinned yet: the plugin's own Ensure pins it
		}
		v, err := version.Parse(e.Version)
		if err != nil || !c.Allows(v) {
			problems[fmt.Sprintf("%s is pinned at %s, and %s needs %s", a, e.Version, n.Fragment, n.Constraint)] = true
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrFragmentPlugins, strings.Join(slices.Sorted(maps.Keys(problems)), "; "))
}
