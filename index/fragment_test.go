// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package index_test

import (
	"testing"
	"time"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/index"
)

func TestBuildListsFragments(t *testing.T) {
	r := registry{dir: t.TempDir()}
	cfg := artifact.FragmentConfig{Name: "kafka", Version: "2.0.0", Schema: artifact.FragmentSchema}
	d, err := artifact.PublishFragment(
		t.Context(),
		r.target(t, "acme/kind-compose/fragment/kafka"),
		cfg,
		[]byte("files"),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	c, err := index.ParseCatalog(
		[]byte("plugins:\n  kind-compose/fragment/kafka:\n    description: Kafka\n    source: https://example.dev/kafka\n"),
	)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := index.Build(t.Context(), "acme", c, r.open, nil, time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	rel := doc.Plugins["kind-compose/fragment/kafka"].Versions["2.0.0"]
	// A fragment is one manifest: the index records its digest and no
	// platforms, and the resolver's index check compares that digest.
	if string(rel.Digest) != string(d.Digest) || rel.Platforms == nil || len(rel.Platforms) != 0 {
		t.Fatalf("release = %+v, want digest %s", rel, d.Digest)
	}
}
