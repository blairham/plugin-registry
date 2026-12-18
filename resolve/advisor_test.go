// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package resolve_test

import (
	"errors"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/index"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/resolve"
	"github.com/blairham/plugin-registry/version"
)

// advise builds an index document recording each published descriptor.
func advise(ds map[string]ocispec.Descriptor, yanked, deprecated map[string]string) *index.Document {
	p := index.Plugin{Versions: map[string]index.Release{}}
	for v, d := range ds {
		p.Versions[v] = index.Release{
			Digest:     digest.Digest(d.Digest),
			Platforms:  []string{linux.String()},
			Yanked:     yanked[v],
			Deprecated: deprecated[v],
		}
	}
	return &index.Document{Plugins: map[string]index.Plugin{"chaos-lab/provider/kind-compose": p}}
}

func TestYankedVersionsAreSkipped(t *testing.T) {
	f := newFixture(t)
	ds := map[string]ocispec.Descriptor{"0.7.0": f.publish(t, "0.7.0", linux), "0.7.1": f.publish(t, "0.7.1", linux)}
	f.r.Advisor = advise(
		ds,
		map[string]string{"0.7.1": "deletes the wrong namespace"},
		map[string]string{"0.7.0": "use 0.8"},
	)

	l := lock.New(linux.String())
	changes, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].To != "0.7.0" || changes[0].Notice != "use 0.8" {
		t.Fatalf("changes = %+v; want 0.7.0 with its deprecation", changes)
	}
	if !strings.Contains(changes[0].String(), "deprecated: use 0.8") {
		t.Fatalf("change reads %q", changes[0])
	}

	// With every allowed version yanked, nothing resolves, and the reason is named.
	f.r.Advisor = advise(ds, map[string]string{"0.7.0": "a", "0.7.1": "deletes the wrong namespace"}, nil)
	_, err = f.r.Ensure(t.Context(), lock.New(linux.String()), f.req(t, "^0.7"), false)
	if !errors.Is(err, version.ErrNoMatch) || !strings.Contains(err.Error(), "deletes the wrong namespace") {
		t.Fatalf("Ensure with all yanked = %v", err)
	}
}

func TestIndexDigestMismatchIsRefused(t *testing.T) {
	f := newFixture(t)
	d := f.publish(t, "0.7.0", linux)
	other := f.publish(t, "0.6.0", linux)
	// The index says 0.7.0 is some other content.
	f.r.Advisor = advise(map[string]ocispec.Descriptor{"0.7.0": other}, nil, nil)
	l := lock.New(linux.String())
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); !errors.Is(err, resolve.ErrIndexMismatch) {
		t.Fatalf("Ensure = %v; want ErrIndexMismatch", err)
	}
	if len(l.Plugins) != 0 {
		t.Fatal("a mismatched version was pinned")
	}
	// The matching digest resolves.
	f.r.Advisor = advise(map[string]ocispec.Descriptor{"0.7.0": d}, nil, nil)
	if _, err := f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
}

func TestAVersionTheIndexDoesNotKnowResolves(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "0.7.0", linux)
	f.r.Advisor = &index.Document{} // published after the index was built
	if _, err := f.r.Ensure(t.Context(), lock.New(linux.String()), f.req(t, "^0.7"), false); err != nil {
		t.Fatal(err)
	}
}
