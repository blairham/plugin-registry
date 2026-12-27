// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package index

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// ErrMovedTag reports a version whose digest differs from the one a previous
// index recorded: somebody re-pushed a published version.
var ErrMovedTag = errors.New("published version changed")

// Catalog is the hand-kept part of the index, a YAML file beside the workflow
// that builds it: which plugins exist, what they are, and which versions are
// yanked or deprecated, with the reason.
type Catalog struct {
	Plugins map[string]Entry `yaml:"plugins"`
}

// Entry is one plugin in the catalog, keyed by "<type>/<name>".
type Entry struct {
	Yanked      map[string]string `yaml:"yanked,omitempty"`
	Deprecated  map[string]string `yaml:"deprecated,omitempty"`
	Description string            `yaml:"description"`
	Source      string            `yaml:"source"`
}

// ParseCatalog reads a catalog, refusing unknown fields and bad keys.
func ParseCatalog(b []byte) (*Catalog, error) {
	var c Catalog
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	for k, e := range c.Plugins {
		if _, err := address.Parse(address.DefaultRegistry+"/x/"+k, address.Defaults{}); err != nil {
			return nil, fmt.Errorf("catalog key %q: %w", k, err)
		}
		for _, m := range []map[string]string{e.Yanked, e.Deprecated} {
			for v, why := range m {
				if _, err := version.Parse(v); err != nil {
					return nil, fmt.Errorf("catalog %s: %w", k, err)
				}
				if why == "" {
					return nil, fmt.Errorf("catalog %s %s: a yank or deprecation needs a reason", k, v)
				}
			}
		}
	}
	return &c, nil
}

// Build reads every catalog plugin's published versions from the registry
// and returns the new index. prev, the index being replaced, may be nil; a
// version prev records with a different digest fails the build, so the index
// never quietly follows a re-pushed tag.
func Build(
	ctx context.Context,
	namespace string,
	c *Catalog,
	open func(context.Context, address.Address) (source.Source, error),
	prev *Document,
	now time.Time,
) (*Document, error) {
	d := &Document{Generated: now.UTC(), Plugins: map[string]Plugin{}}
	for _, k := range slices.Sorted(maps.Keys(c.Plugins)) {
		a, err := address.Parse(address.DefaultRegistry+"/"+namespace+"/"+k, address.Defaults{})
		if err != nil {
			return nil, err
		}
		src, err := open(ctx, a)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		p, err := buildPlugin(ctx, a, src, c.Plugins[k], prev)
		if errors.Is(err, source.ErrUnreadable) {
			// Not published yet, or not public yet. The index is advisory,
			// so it is built without this plugin, keeping what the previous
			// index knew of it; Skipped says so.
			d.Skipped = append(d.Skipped, fmt.Sprintf("%s: %v", k, err))
			if old, ok := prev.plugin(k); ok {
				e := c.Plugins[k]
				kept := Plugin{Description: e.Description, Source: e.Source, Versions: map[string]Release{}}
				for v, r := range old.Versions {
					r.Yanked, r.Deprecated = e.Yanked[v], e.Deprecated[v]
					kept.Versions[v] = r
				}
				d.Plugins[k] = kept
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		d.Plugins[k] = p
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return d, nil
}

func buildPlugin(ctx context.Context, a address.Address, src source.Source, e Entry, prev *Document) (Plugin, error) {
	tags, err := source.Tags(ctx, src)
	if err != nil {
		return Plugin{}, fmt.Errorf("listing versions: %w", err)
	}
	p := Plugin{Description: e.Description, Source: e.Source, Versions: map[string]Release{}}
	for _, t := range tags {
		v, perr := version.Parse(t)
		if perr != nil {
			continue // not a version tag: an attachment or something else
		}
		r, ierr := release(ctx, a, src, t)
		if ierr != nil {
			return Plugin{}, fmt.Errorf("%s: %w", t, ierr)
		}
		if old, ok := prev.Release(a, v); ok && old.Digest != r.Digest {
			return Plugin{}, fmt.Errorf("%w: %s was %s and is now %s", ErrMovedTag, t, old.Digest, r.Digest)
		}
		r.Yanked, r.Deprecated = e.Yanked[t], e.Deprecated[t]
		p.Versions[t] = r
	}
	// A version prev knew that the registry no longer lists stays: the digest
	// is still what that version was, and a lock may pin it.
	if prev != nil {
		for v, r := range prev.Plugins[Key(a)].Versions {
			if _, still := p.Versions[v]; !still {
				r.Yanked, r.Deprecated = e.Yanked[v], e.Deprecated[v]
				p.Versions[v] = r
			}
		}
	}
	return p, nil
}

// release reads one published version: a plugin's image index, or a
// fragment's single manifest, which covers every platform and so lists none.
func release(ctx context.Context, a address.Address, src source.Source, tag string) (Release, error) {
	if a.Kind == FragmentKind {
		d, err := artifact.ResolveFragment(ctx, src, tag)
		if err != nil {
			return Release{}, err
		}
		return Release{Digest: d, Platforms: []string{}}, nil
	}
	idx, err := artifact.Inspect(ctx, src, tag)
	if err != nil {
		return Release{}, err
	}
	return Release{Digest: idx.Digest, Platforms: slices.Sorted(maps.Keys(idx.Platforms))}, nil
}

// FragmentKind is the address kind whose artifacts are fragments.
const FragmentKind = "fragment"

func (d *Document) plugin(k string) (Plugin, bool) {
	if d == nil {
		return Plugin{}, false
	}
	p, ok := d.Plugins[k]
	return p, ok
}
