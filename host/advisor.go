// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// IndexTrust is the identity the namespace's index must be signed by: the
// index workflow of its plugin-registry repository, on the default branch.
func IndexTrust(namespace string) Trust {
	return Trust{
		Namespace: namespace,
		Issuer:    GitHubActionsIssuer,
		Identity:  `^https://github\.com/` + namespace + `/plugin-registry/\.github/workflows/index\.yml@` + index.Ref + `$`,
	}
}

// Index fetches and verifies the plugin index for a namespace, through the
// namespace's mirror.
func (h *Host) Index(ctx context.Context, namespace string) (*index.Document, error) {
	a := address.Address{Registry: address.DefaultRegistry, Namespace: namespace, Name: index.Name}
	loc := h.location(a)
	o := source.Options{}
	if plain, ok := strings.CutPrefix(loc, "http://"); ok {
		loc, o.PlainHTTP = plain, true
	}
	src, err := source.Open(ctx, loc, index.Repository(namespace), o)
	if err != nil {
		return nil, err
	}
	trust := h.IndexTrust
	if len(trust) == 0 {
		trust = []Trust{IndexTrust(namespace)}
	}
	tr, err := h.trustedRoot()
	if err != nil {
		return nil, err
	}
	v := &signature.Verifier{Root: tr}
	for _, t := range trust {
		v.Policies = append(v.Policies, signature.Policy(t))
	}
	if strings.HasPrefix(loc, source.LayoutScheme) {
		v.Keys = h.DevKeys
	}
	return index.Fetch(ctx, src, func(ctx context.Context, src source.Source, d digest.Digest) error {
		_, verr := v.VerifyRef(ctx, src, namespace, index.Ref, d)
		return verr
	})
}

// lazyAdvisor fetches a namespace's index the first time the resolver asks
// about one of its plugins, so a run whose lock already answers everything
// never fetches it. A fetch that fails is reported once and resolution goes
// on without the index, as the design requires.
type lazyAdvisor struct {
	ctx  context.Context //nolint:containedctx // the resolver's Advisor has no context parameter
	h    *Host
	docs map[string]*index.Document
	mu   sync.Mutex
}

func (l *lazyAdvisor) Release(a address.Address, v version.Version) (index.Release, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	d, seen := l.docs[a.Namespace]
	if !seen {
		var err error
		if d, err = l.h.Index(l.ctx, a.Namespace); err != nil {
			l.h.notice("%s: plugin index for %s unavailable (%v); resolving without it\n", l.h.Name, a.Namespace, err)
			d = nil
		}
		l.docs[a.Namespace] = d
	}
	return d.Release(a, v)
}

// YankedPins returns a notice for every pin in the lock that its index marks
// yanked. A yanked pin keeps working; this is how its user hears about it.
func (h *Host) YankedPins(ctx context.Context) ([]string, error) {
	l, err := h.Lock()
	if err != nil {
		return nil, err
	}
	adv := &lazyAdvisor{ctx: ctx, h: h, docs: map[string]*index.Document{}}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(l.Plugins)) {
		e := l.Plugins[k]
		a, perr := address.Parse(k, address.Defaults{})
		if perr != nil {
			return nil, perr
		}
		v, perr := version.Parse(e.Version)
		if perr != nil {
			return nil, perr
		}
		if r, ok := adv.Release(a, v); ok && r.Yanked != "" {
			out = append(out, k+" "+e.Version+" is yanked: "+r.Yanked)
		}
	}
	return out, nil
}
