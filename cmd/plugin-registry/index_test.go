// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/host"
)

func TestIndexTrust(t *testing.T) {
	def, err := indexTrust(indexBuildOptions{Namespace: "acme"})
	if err != nil || def != host.IndexTrust("acme") {
		t.Fatalf("without -identity: %+v, %v; want host.IndexTrust", def, err)
	}

	id := `^https://github\.com/acme/tools/\.github/workflows/index\.yml@refs/heads/main$`
	got, err := indexTrust(indexBuildOptions{Namespace: "acme", Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	want := host.IndexTrust("acme")
	want.Identity = id
	if got != want {
		t.Fatalf("with -identity: %+v, want %+v", got, want)
	}

	if _, err := indexTrust(indexBuildOptions{Namespace: "acme", Identity: "("}); err == nil {
		t.Fatal("a bad -identity was accepted")
	}
}

func TestIndexBuildRefusesABadIdentity(t *testing.T) {
	out := cmd(t, 1, "index", "build", "-namespace=acme", "-catalog=nope.yaml", "-identity=(")
	if !strings.Contains(out, "-identity") {
		t.Fatalf("output: %s", out)
	}
}
