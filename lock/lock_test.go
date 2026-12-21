// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package lock_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
)

const addr = "ghcr.io/blairham/chaos-lab/provider/kind-compose"

func entry(n int) lock.Entry {
	d := func(s string) string { return string(digest.FromBytes([]byte(fmt.Sprint(s, n)))) }
	return lock.Entry{
		Version:    "0.7.0",
		Constraint: "^0.7",
		Digest:     digest.Digest(d("index")),
		Platforms:  map[string]string{"darwin/arm64": d("mac"), "linux/amd64": d("linux")},
		Signer: lock.Signer{
			Issuer:   "https://token.actions.githubusercontent.com",
			Identity: "https://github.com/blairham/kind-compose-provider/.github/workflows/release.yml@refs/tags/v0.7.0",
		},
	}
}

func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chaos-lab.lock")
	l := lock.New("linux/amd64", "darwin/arm64")
	l.Plugins[addr] = entry(1)
	if err := l.Write(path); err != nil {
		t.Fatal(err)
	}
	got, ok, err := lock.Read(path)
	if err != nil || !ok {
		t.Fatalf("Read = %v, %v", ok, err)
	}
	if got.Plugins[addr].Digest != l.Plugins[addr].Digest || len(got.Platforms) != 2 {
		t.Fatalf("round trip lost data: %+v", got)
	}
	// Deterministic: the same lock encodes to the same bytes.
	a, _ := l.Marshal()
	b, _ := got.Marshal()
	if string(a) != string(b) {
		t.Fatalf("encoding is not stable:\n%s\n---\n%s", a, b)
	}
	if !strings.Contains(string(a), "darwin/arm64") {
		t.Fatalf("encoded lock lacks its platforms:\n%s", a)
	}
}

func TestReadMissingIsEmpty(t *testing.T) {
	l, ok, err := lock.Read(filepath.Join(t.TempDir(), "none.lock"))
	if err != nil || ok || len(l.Plugins) != 0 {
		t.Fatalf("Read(missing) = %+v, %v, %v", l, ok, err)
	}
}

func TestParseRejects(t *testing.T) {
	good, err := func() ([]byte, error) {
		l := lock.New("linux/amd64")
		l.Plugins[addr] = entry(1)
		return l.Marshal()
	}()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Parse(good); err != nil {
		t.Fatalf("Parse(good) = %v; the instrument must accept a valid lock first", err)
	}
	tests := map[string]string{
		"unknown key":    strings.Replace(string(good), "version: 1", "version: 1\nextra: true", 1),
		"newer format":   strings.Replace(string(good), "version: 1", "version: 2", 1),
		"bad digest":     strings.Replace(string(good), "sha256:", "md5:", 1),
		"bad version":    strings.Replace(string(good), "version: 0.7.0", "version: v0.7.0", 1),
		"bad constraint": strings.Replace(string(good), `constraint: ^0.7`, `constraint: "not a range"`, 1),
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if in == string(good) {
				t.Fatal("the mutation changed nothing")
			}
			if _, err := lock.Parse([]byte(in)); !errors.Is(err, lock.ErrInvalid) {
				t.Fatalf("Parse = %v; want ErrInvalid", err)
			}
		})
	}
}

func TestFrozen(t *testing.T) {
	l := lock.New("darwin/arm64", "linux/amd64")
	other := "ghcr.io/blairham/chaos-lab/provider/k3s"

	err := l.CheckFrozen([]string{addr})
	if !errors.Is(err, lock.ErrFrozen) || !strings.Contains(err.Error(), addr) {
		t.Fatalf("empty lock: err = %v; want ErrFrozen naming %s", err, addr)
	}

	l.Plugins[addr] = entry(1)
	if err := l.CheckFrozen([]string{addr}); err != nil {
		t.Fatalf("fully pinned: err = %v", err)
	}

	// A platform added after the entry was resolved makes the entry incomplete.
	l.AddPlatform("linux/arm64")
	l.Plugins[other] = entry(2)
	m := l.Missing([]string{addr, other})
	if len(m) != 2 || !strings.Contains(m[0], "linux/arm64") {
		t.Fatalf("Missing = %v; want both entries lacking linux/arm64", m)
	}
}

func TestUpdateSerializesWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chaos-lab.lock")
	const writers = 16
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			errs <- lock.Update(context.Background(), path, func(l *lock.Lock) error {
				l.AddPlatform("linux/amd64")
				l.Plugins[fmt.Sprintf("ghcr.io/blairham/chaos-lab/scenario/s%d", i)] = entry(i)
				return nil
			})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	l, _, err := lock.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	// Without the file lock, read-modify-write races lose entries.
	if len(l.Plugins) != writers {
		t.Fatalf("%d entries after %d serialized writers", len(l.Plugins), writers)
	}
}

func TestUpdateWritesNothingOnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chaos-lab.lock")
	boom := errors.New("boom")
	if err := lock.Update(context.Background(), path, func(*lock.Lock) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed update wrote the lock: %v", err)
	}
}

func TestSignerSameAs(t *testing.T) {
	const wf = "https://github.com/acme/p/.github/workflows/publish-plugin.yml"
	iss := "https://token.actions.githubusercontent.com"
	s := lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/v0.1.0"}
	for _, tc := range []struct {
		o    lock.Signer
		same bool
	}{
		{lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/v0.2.0"}, true},
		{lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/v0.1.0"}, true},
		{lock.Signer{Issuer: "https://other.example", Identity: wf + "@refs/tags/v0.2.0"}, false},
		{lock.Signer{Issuer: iss, Identity: "https://github.com/acme/p/.github/workflows/x.yml@refs/tags/v0.2.0"}, false},
		{lock.Signer{Issuer: iss, Identity: "https://github.com/evil/p/.github/workflows/publish-plugin.yml@refs/tags/v0.2.0"}, false},
		{lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/fragments/v0.2.0"}, false},
		{lock.Signer{Issuer: iss, Identity: wf + "@refs/heads/main"}, false},
		{lock.Signer{Issuer: iss, Identity: wf}, false},
		{lock.Signer{Issuer: iss, Identity: wf + "@refs/heads/vendor"}, false},
	} {
		if got := s.SameAs(tc.o); got != tc.same {
			t.Errorf("%s vs %s: %v, want %v", s.Identity, tc.o.Identity, got, tc.same)
		}
	}
	f := lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/fragments/v0.1.0"}
	if !f.SameAs(lock.Signer{Issuer: iss, Identity: wf + "@refs/tags/fragments/v0.3.1"}) {
		t.Error("a fragment's next version under the same tag prefix is a new signer")
	}
}

// A branch is its own kind of ref, even one that starts with a v.
func TestSignerBranchesAreNotVersions(t *testing.T) {
	const id = "https://github.com/acme/p/.github/workflows/w.yml@refs/heads/"
	a, b := lock.Signer{Identity: id + "vendor"}, lock.Signer{Identity: id + "victory"}
	if a.SameAs(b) {
		t.Error("two branches are one kind of ref")
	}
}
