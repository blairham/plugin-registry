// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package artifact_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/source"
)

// lagging is a registry that has not caught up with its own writes, as ghcr
// was for #24: while lag is on, a manifest read by digest is a 404, and the
// first putMisses manifest writes by tag are too.
type lagging struct {
	next      http.Handler
	lag       atomic.Bool
	putMisses atomic.Int32
	puts      atomic.Int32
}

func (l *lagging) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if i := strings.Index(r.URL.Path, "/manifests/"); i >= 0 && l.lag.Load() {
		ref := r.URL.Path[i+len("/manifests/"):]
		switch {
		case (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(ref, "sha256:"):
			http.Error(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`, http.StatusNotFound)
			return
		case r.Method == http.MethodPut && !strings.HasPrefix(ref, "sha256:"):
			l.puts.Add(1)
			if l.putMisses.Add(-1) >= 0 {
				http.Error(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`, http.StatusNotFound)
				return
			}
		}
	}
	l.next.ServeHTTP(w, r)
}

func laggingRegistry(t *testing.T, putMisses int32) (*lagging, source.Target) {
	t.Helper()
	l := &lagging{next: registry.New()}
	l.lag.Store(true)
	l.putMisses.Store(putMisses)
	srv := httptest.NewServer(l)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, err := source.Open(t.Context(), u.Host, repo, source.Options{PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	return l, s
}

// A registry that cannot yet read back what it just accepted still takes the
// tag: publishing never reads the manifest back to tag it.
func TestPublishTagsWithoutReadingTheManifestBack(t *testing.T) {
	ctx := t.Context()
	l, s := laggingRegistry(t, 0)
	id, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, fs := laggingRegistry(t, 0)
	fd, err := artifact.PublishFragment(ctx, fs, kafka("2.0.0"), []byte("kafka files"), nil)
	if err != nil {
		t.Fatalf("fragment: %v", err)
	}
	l.lag.Store(false)
	idx, err := artifact.Inspect(ctx, s, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	if idx.Digest.String() != id.Digest.String() {
		t.Fatalf("0.7.0 is %s; published %s", idx.Digest, id.Digest)
	}
	if fd.Digest == "" {
		t.Fatal("the fragment has no digest")
	}
}

// A tag write the registry answers 404 is retried.
func TestPublishRetriesATagTheRegistryHasNotCaughtUpWith(t *testing.T) {
	artifact.NoTagWait(t)
	ctx := t.Context()
	l, s := laggingRegistry(t, 2)
	if _, err := artifact.Publish(ctx, s, base("0.7.0"), bins("0.7.0"), nil); err != nil {
		t.Fatal(err)
	}
	if n := l.puts.Load(); n != 3 {
		t.Fatalf("tag writes = %d; want 3 (two 404s, then the tag)", n)
	}
	l.lag.Store(false)
	if _, err := artifact.Inspect(ctx, s, "0.7.0"); err != nil {
		t.Fatal(err)
	}
}

// A registry that never catches up fails the publish, naming the version and
// the digest, after a bounded number of tries.
func TestPublishGivesUpOnATagThatNeverLands(t *testing.T) {
	artifact.NoTagWait(t)
	l, s := laggingRegistry(t, 1000)
	id, err := artifact.Publish(t.Context(), s, base("0.7.0"), bins("0.7.0"), nil)
	if err == nil {
		t.Fatalf("published %v to a registry that refuses every tag", id)
	}
	if !strings.Contains(err.Error(), "tagging 0.7.0: sha256:") {
		t.Fatalf("error = %v; want the version and the digest", err)
	}
	if n := l.puts.Load(); n != 5 {
		t.Fatalf("tag writes = %d; want 5", n)
	}
}
