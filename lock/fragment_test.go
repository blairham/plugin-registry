// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package lock_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
)

const fragmentAddr = "ghcr.io/acme/kind-compose/fragment/kafka"

func fragment() lock.FragmentEntry {
	return lock.FragmentEntry{
		Version:    "2.1.0",
		Digest:     digest.FromBytes([]byte("kafka")),
		RequiredBy: map[string]string{"project#events": "^2"},
		Signer:     lock.Signer{Issuer: "https://issuer.example.dev", Identity: "publish-plugin.yml@refs/tags/v2.1.0"},
	}
}

func TestALockWithoutFragmentsEncodesAsBefore(t *testing.T) {
	l := lock.New("linux/amd64")
	l.Plugins[addr] = entry(1)
	b, err := l.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	// Every lock written before fragments existed stays byte-for-byte the same.
	if strings.Contains(string(b), "fragments") {
		t.Fatalf("a lock with no fragments mentions them:\n%s", b)
	}
	l.Fragments = map[string]lock.FragmentEntry{fragmentAddr: fragment()}
	b, err = l.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := lock.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fragments[fragmentAddr].RequiredBy["project#events"] != "^2" {
		t.Fatalf("round trip lost the fragment: %+v", got.Fragments)
	}
}

func TestFragmentEntriesValidate(t *testing.T) {
	tests := map[string]func(*lock.FragmentEntry){
		"no requirer":           func(e *lock.FragmentEntry) { e.RequiredBy = nil },
		"requirer without name": func(e *lock.FragmentEntry) { e.RequiredBy = map[string]string{"project": "^2"} },
		"constraint excludes it": func(e *lock.FragmentEntry) {
			e.RequiredBy["ghcr.io/acme/kind-compose/fragment/connect#kafka"] = "^3"
		},
		"bad digest":  func(e *lock.FragmentEntry) { e.Digest = "sha256:nope" },
		"bad version": func(e *lock.FragmentEntry) { e.Version = "v2.1.0" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			l := lock.New("linux/amd64")
			e := fragment()
			mutate(&e)
			l.Fragments = map[string]lock.FragmentEntry{fragmentAddr: e}
			if err := l.Validate(); !errors.Is(err, lock.ErrInvalid) {
				t.Fatalf("Validate = %v", err)
			}
		})
	}
	l := lock.New("linux/amd64")
	l.Fragments = map[string]lock.FragmentEntry{fragmentAddr: fragment()}
	if err := l.Validate(); err != nil {
		t.Fatalf("a good entry: %v", err)
	}
}
