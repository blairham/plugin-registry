// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package resolve_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/resolve"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// fragments is a layout holding any number of fragment repositories, and a
// resolver reading it.
type fragments struct {
	r     *resolve.Resolver
	dir   string
	opens int
}

func newFragments(t *testing.T) *fragments {
	t.Helper()
	f := &fragments{dir: t.TempDir()}
	f.r = &resolve.Resolver{
		Open: func(ctx context.Context, a address.Address) (source.Source, error) {
			f.opens++
			return source.Open(ctx, source.LayoutScheme+f.dir, a.Repository(), source.Options{})
		},
		Verifier: &fakeVerifier{identity: "publish-plugin.yml@refs/tags/v"},
		Cache:    cache.Cache{Dir: t.TempDir()},
	}
	return f
}

func fragAddr(t *testing.T, name string) address.Address {
	t.Helper()
	a, err := address.Parse("acme/kind-compose/fragment/"+name, address.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// publish pushes name@v, requiring deps ("<name>=<from>@<range>") and plugins.
func (f *fragments) publish(t *testing.T, name, v string, deps, plugins map[string]string) {
	t.Helper()
	a := fragAddr(t, name)
	dst, err := source.Open(t.Context(), source.LayoutScheme+f.dir, a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := artifact.FragmentConfig{Name: name, Version: v, Schema: artifact.FragmentSchema}
	cfg.Requires.Plugins = plugins
	for n, s := range deps {
		from, rng, _ := strings.Cut(s, "@")
		if cfg.Requires.Fragments == nil {
			cfg.Requires.Fragments = map[string]artifact.FragmentDependency{}
		}
		cfg.Requires.Fragments[n] = artifact.FragmentDependency{From: from, Version: rng}
	}
	if _, err := artifact.PublishFragment(t.Context(), dst, cfg, []byte(name+" "+v), nil); err != nil {
		t.Fatal(err)
	}
}

func use(t *testing.T, name, from, c string) resolve.FragmentRequirement {
	t.Helper()
	vc, err := version.ParseConstraint(c)
	if err != nil {
		t.Fatal(err)
	}
	return resolve.FragmentRequirement{Name: name, Address: fragAddr(t, from), Constraint: vc}
}

func pinned(l *lock.Lock, name string) string {
	return l.Fragments["ghcr.io/acme/kind-compose/fragment/"+name].Version
}

func TestFragmentsResolveTransitively(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "zookeeper", "3.1.0", nil, nil)
	f.publish(t, "zookeeper", "4.0.0", nil, nil)
	f.publish(t, "kafka", "2.1.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^3"},
		map[string]string{"kind-compose/provider/kind-aws": "^0.9"})
	l := lock.New(linux.String())

	res, err := f.r.EnsureFragments(t.Context(), l, []resolve.FragmentRequirement{use(t, "events", "kafka", "^2")}, false)
	if err != nil {
		t.Fatal(err)
	}
	// The three-segment dependency took kafka's namespace, and its range kept
	// zookeeper below 4.
	if pinned(l, "kafka") != "2.1.0" || pinned(l, "zookeeper") != "3.1.0" || len(res.Changes) != 2 {
		t.Fatalf("lock = %+v, changes = %v", l.Fragments, res.Changes)
	}
	zk := l.Fragments["ghcr.io/acme/kind-compose/fragment/zookeeper"]
	if zk.RequiredBy["ghcr.io/acme/kind-compose/fragment/kafka#zk"] != "^3" || zk.Signer.Identity == "" {
		t.Fatalf("zookeeper entry = %+v", zk)
	}
	if len(res.Plugins) != 1 || res.Plugins[0].Plugin != "kind-compose/provider/kind-aws" ||
		res.Plugins[0].Fragment != "ghcr.io/acme/kind-compose/fragment/kafka" {
		t.Fatalf("plugin needs = %+v", res.Plugins)
	}
	// Resolving a fragment never pins a plugin.
	if len(l.Plugins) != 0 {
		t.Fatalf("plugins pinned: %v", l.Plugins)
	}
	if err = l.Validate(); err != nil {
		t.Fatalf("resolver wrote an invalid lock: %v", err)
	}

	// Again, with everything pinned and cached: no change and no source opened.
	f.opens = 0
	res, err = f.r.EnsureFragments(t.Context(), l, []resolve.FragmentRequirement{use(t, "events", "kafka", "^2")}, false)
	if err != nil || len(res.Changes) != 0 || f.opens != 0 {
		t.Fatalf("second Ensure = %v, %v, opened %d sources", res.Changes, err, f.opens)
	}
}

func TestFragmentsOneVersionSatisfiesEveryRequirer(t *testing.T) {
	f := newFragments(t)
	for _, v := range []string{"3.0.0", "3.1.0", "3.2.0"} {
		f.publish(t, "zookeeper", v, nil, nil)
	}
	f.publish(t, "kafka", "2.0.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@~3.1.0"}, nil)
	l := lock.New(linux.String())

	// The project asks for ^3 itself; kafka narrows it to 3.1.x. One version,
	// recorded with both requirements.
	roots := []resolve.FragmentRequirement{use(t, "events", "kafka", "^2"), use(t, "coord", "zookeeper", "^3")}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatal(err)
	}
	zk := l.Fragments["ghcr.io/acme/kind-compose/fragment/zookeeper"]
	if zk.Version != "3.1.0" || len(zk.RequiredBy) != 2 || zk.RequiredBy["project#coord"] != "^3" {
		t.Fatalf("zookeeper = %+v", zk)
	}
}

func TestFragmentsConflictNamesEveryRequirer(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "zookeeper", "3.0.0", nil, nil)
	f.publish(t, "zookeeper", "4.0.0", nil, nil)
	f.publish(t, "kafka", "2.0.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^3"}, nil)
	l := lock.New(linux.String())

	roots := []resolve.FragmentRequirement{use(t, "events", "kafka", "^2"), use(t, "coord", "zookeeper", "^4")}
	_, err := f.r.EnsureFragments(t.Context(), l, roots, false)
	if !errors.Is(err, resolve.ErrFragmentConflict) ||
		!strings.Contains(err.Error(), "project#coord wants ^4") ||
		!strings.Contains(err.Error(), "fragment/kafka#zk wants ^3") {
		t.Fatalf("err = %v", err)
	}
	if len(l.Fragments) != 0 {
		t.Fatalf("a failed resolution changed the lock: %v", l.Fragments)
	}
}

func TestFragmentsBacktrackToAnOlderRequirer(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "zookeeper", "3.0.0", nil, nil)
	f.publish(t, "zookeeper", "4.0.0", nil, nil)
	f.publish(t, "kafka", "2.0.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^3"}, nil)
	f.publish(t, "kafka", "2.1.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^4"}, nil)
	l := lock.New(linux.String())

	// The newest kafka needs zookeeper 4, which the project's own ^3 forbids.
	// The older kafka needs zookeeper 3, so that is the answer.
	roots := []resolve.FragmentRequirement{use(t, "events", "kafka", "^2"), use(t, "coord", "zookeeper", "^3")}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatalf("a solvable graph was refused: %v", err)
	}
	if pinned(l, "kafka") != "2.0.0" || pinned(l, "zookeeper") != "3.0.0" {
		t.Fatalf("kafka %s, zookeeper %s; want 2.0.0 and 3.0.0", pinned(l, "kafka"), pinned(l, "zookeeper"))
	}
	if err := l.Validate(); err != nil {
		t.Fatalf("resolver wrote an invalid lock: %v", err)
	}
}

func TestFragmentsBacktrackThroughADeeperChain(t *testing.T) {
	f := newFragments(t)
	// connect -> kafka -> zookeeper; only the oldest connect leads to a kafka
	// whose zookeeper the project allows.
	f.publish(t, "zookeeper", "3.0.0", nil, nil)
	f.publish(t, "zookeeper", "4.0.0", nil, nil)
	f.publish(t, "kafka", "2.0.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^3"}, nil)
	f.publish(t, "kafka", "3.0.0", map[string]string{"zk": "kind-compose/fragment/zookeeper@^4"}, nil)
	f.publish(t, "connect", "1.0.0", map[string]string{"kafka": "kind-compose/fragment/kafka@^2"}, nil)
	f.publish(t, "connect", "1.1.0", map[string]string{"kafka": "kind-compose/fragment/kafka@^3"}, nil)
	l := lock.New(linux.String())

	roots := []resolve.FragmentRequirement{use(t, "sink", "connect", "^1"), use(t, "coord", "zookeeper", "^3")}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatalf("a solvable graph was refused: %v", err)
	}
	if pinned(l, "connect") != "1.0.0" || pinned(l, "kafka") != "2.0.0" || pinned(l, "zookeeper") != "3.0.0" {
		t.Fatalf("connect %s, kafka %s, zookeeper %s", pinned(l, "connect"), pinned(l, "kafka"), pinned(l, "zookeeper"))
	}
}

func TestFragmentsAllowACycle(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "a", "1.0.0", map[string]string{"b": "kind-compose/fragment/b@^1"}, nil)
	f.publish(t, "b", "1.0.0", map[string]string{"a": "kind-compose/fragment/a@^1"}, nil)
	l := lock.New(linux.String())
	if _, err := f.r.EnsureFragments(
		t.Context(),
		l,
		[]resolve.FragmentRequirement{use(t, "x", "a", "^1")},
		false,
	); err != nil {
		t.Fatal(err)
	}
	if pinned(l, "a") != "1.0.0" || pinned(l, "b") != "1.0.0" {
		t.Fatalf("lock = %+v", l.Fragments)
	}
}

func TestFragmentsEnsureKeepsPinsAndUpdateMovesThem(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	l := lock.New(linux.String())
	roots := []resolve.FragmentRequirement{use(t, "cache", "redis", "^1")}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatal(err)
	}
	f.publish(t, "redis", "1.1.0", nil, nil)

	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil || pinned(l, "redis") != "1.0.0" {
		t.Fatalf("Ensure moved a pin that still answers: %s, %v", pinned(l, "redis"), err)
	}
	res, err := f.r.UpdateFragments(t.Context(), l, roots, nil)
	if err != nil || pinned(l, "redis") != "1.1.0" || len(res.Changes) != 1 || res.Changes[0].From != "1.0.0" {
		t.Fatalf("Update = %v, %v; pinned %s", res.Changes, err, pinned(l, "redis"))
	}
}

func TestFragmentsEnsureRepinsWhatARequirementNoLongerAllows(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	f.publish(t, "redis", "1.1.0", nil, nil)
	l := lock.New(linux.String())
	if _, err := f.r.EnsureFragments(
		t.Context(),
		l,
		[]resolve.FragmentRequirement{use(t, "cache", "redis", "~1.0")},
		false,
	); err != nil {
		t.Fatal(err)
	}
	res, err := f.r.EnsureFragments(t.Context(), l, []resolve.FragmentRequirement{use(t, "cache", "redis", "^1.1")}, false)
	if err != nil || pinned(l, "redis") != "1.1.0" || len(res.Changes) != 1 {
		t.Fatalf("Ensure kept a pin the requirement no longer allows: %s, %v, %v", pinned(l, "redis"), res.Changes, err)
	}
}

func TestFragmentsDropWhatNothingRequires(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	f.publish(t, "postgres", "16.0.0", nil, nil)
	l := lock.New(linux.String())
	both := []resolve.FragmentRequirement{use(t, "cache", "redis", "^1"), use(t, "db", "postgres", "^16")}
	if _, err := f.r.EnsureFragments(t.Context(), l, both, false); err != nil {
		t.Fatal(err)
	}
	res, err := f.r.EnsureFragments(t.Context(), l, both[:1], false)
	if err != nil || len(l.Fragments) != 1 || len(res.Changes) != 1 || res.Changes[0].String() !=
		"ghcr.io/acme/kind-compose/fragment/postgres 16.0.0 removed" {
		t.Fatalf("changes = %v, %v; lock %v", res.Changes, err, l.Fragments)
	}
	if _, err := f.r.EnsureFragments(t.Context(), l, nil, false); err != nil || l.Fragments != nil {
		t.Fatalf("no fragments left: %v, %v", l.Fragments, err)
	}
}

func TestFragmentsFrozen(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	l := lock.New(linux.String())
	roots := []resolve.FragmentRequirement{use(t, "cache", "redis", "^1")}

	if _, err := f.r.EnsureFragments(t.Context(), l, roots, true); !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("frozen with nothing pinned: %v", err)
	}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, true); err != nil {
		t.Fatalf("frozen with everything pinned: %v", err)
	}
	// A changed constraint that the pin still satisfies is still a lock the
	// config no longer matches.
	if _, err := f.r.EnsureFragments(
		t.Context(),
		l,
		[]resolve.FragmentRequirement{use(t, "cache", "redis", "~1.0")},
		true,
	); !errors.Is(
		err,
		lock.ErrFrozen,
	) {
		t.Fatalf("frozen with a changed requirement: %v", err)
	}
	if _, err := f.r.EnsureFragments(t.Context(), l, nil, true); !errors.Is(err, lock.ErrFrozen) {
		t.Fatalf("frozen with an unrequired pin: %v", err)
	}
}

func TestFragmentsRefuseAMovedTag(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	l := lock.New(linux.String())
	roots := []resolve.FragmentRequirement{use(t, "cache", "redis", "^1")}
	if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
		t.Fatal(err)
	}
	// Re-push 1.0.0 with other content, as a registry without immutable tags
	// allows.
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	a := fragAddr(t, "redis")
	dst, err := source.Open(t.Context(), source.LayoutScheme+f.dir, a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := artifact.FragmentConfig{Name: "redis", Version: "1.0.0", Schema: artifact.FragmentSchema}
	if _, err := artifact.PublishFragment(t.Context(), dst, cfg, []byte("different"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.UpdateFragments(t.Context(), l, roots, nil); !errors.Is(err, resolve.ErrTagMoved) {
		t.Fatalf("err = %v", err)
	}
}

func TestFragmentsRefuseANonFragmentAddress(t *testing.T) {
	f := newFragments(t)
	a, err := address.Parse("acme/kind-compose/provider/kind-aws", address.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := version.ParseConstraint("^1")
	_, err = f.r.EnsureFragments(t.Context(), lock.New(linux.String()),
		[]resolve.FragmentRequirement{{Name: "x", Address: a, Constraint: c}}, false)
	if err == nil || !strings.Contains(err.Error(), "is a provider, not a fragment") {
		t.Fatalf("err = %v", err)
	}
}

func TestFragmentFilesInstallOffline(t *testing.T) {
	f := newFragments(t)
	f.publish(t, "redis", "1.0.0", nil, nil)
	l := lock.New(linux.String())
	if _, err := f.r.EnsureFragments(
		t.Context(),
		l,
		[]resolve.FragmentRequirement{use(t, "cache", "redis", "^1")},
		false,
	); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.Fragment(t.Context(), l, fragAddr(t, "redis"))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(got.Files); err != nil || string(b) != "redis 1.0.0" {
		t.Fatalf("files = %q, %v", b, err)
	}
	// With the registry gone, the cache answers.
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Fragment(t.Context(), l, fragAddr(t, "redis")); err != nil {
		t.Fatalf("offline: %v", err)
	}
}

// A fragment's next version, signed by the same workflow from its own tag, is
// no signer change (#21); one from another workflow is.
func TestFragmentsUpdateWithinOneWorkflowKeepsTheSigner(t *testing.T) {
	for next, want := range map[string]bool{
		"https://github.com/acme/f/.github/workflows/publish-fragment.yml": false,
		"https://github.com/acme/f/.github/workflows/other.yml":            true,
	} {
		f := newFragments(t)
		v := f.r.Verifier.(*fakeVerifier) //nolint:forcetypeassert // newFragments' own
		v.identity, v.tagged = "https://github.com/acme/f/.github/workflows/publish-fragment.yml", true
		f.publish(t, "redis", "1.0.0", nil, nil)
		l := lock.New(linux.String())
		roots := []resolve.FragmentRequirement{use(t, "cache", "redis", "^1")}
		if _, err := f.r.EnsureFragments(t.Context(), l, roots, false); err != nil {
			t.Fatal(err)
		}
		f.publish(t, "redis", "1.1.0", nil, nil)
		v.identity = next
		res, err := f.r.UpdateFragments(t.Context(), l, roots, nil)
		if err != nil || len(res.Changes) != 1 || res.Changes[0].SignerChanged != want {
			t.Errorf("%s: Update = %v, %v; want a signer change %v", next, res.Changes, err, want)
		}
	}
}
