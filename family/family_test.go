// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package family_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/family"
)

func provider() family.Family {
	return family.Family{
		Name:      "cluster-provider",
		Type:      "cluster/provider",
		Protocols: []int{1, 2},
		Cookie:    family.Cookie{Key: "ACME_CLUSTER_PROVIDER", Value: "cluster-provider"},
	}
}

func engine() family.Family {
	return family.Family{
		Name:      "stack-engine",
		Type:      "stack/engine",
		Protocols: []int{1},
		Cookie:    family.Cookie{Key: "ACME_STACK_ENGINE", Value: "stack-engine"},
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]func(*family.Family){
		"name":         func(f *family.Family) { f.Name = "Cluster Provider" },
		"short type":   func(f *family.Family) { f.Type = "provider" },
		"bad type":     func(f *family.Family) { f.Type = "cluster/Provider" },
		"no protocols": func(f *family.Family) { f.Protocols = nil },
		"zero":         func(f *family.Family) { f.Protocols = []int{0, 1} },
		"descending":   func(f *family.Family) { f.Protocols = []int{2, 1} },
		"repeated":     func(f *family.Family) { f.Protocols = []int{1, 1} },
		"no cookie":    func(f *family.Family) { f.Cookie.Value = "" },
	}
	if err := provider().Validate(); err != nil {
		t.Fatalf("valid family: %v", err)
	}
	for name, mutate := range bad {
		f := provider()
		mutate(&f)
		if err := f.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil", name)
		}
	}
}

func TestRegisterRefusesCollisions(t *testing.T) {
	for name, mutate := range map[string]func(*family.Family){
		"same name":   func(f *family.Family) { f.Name = "cluster-provider" },
		"same type":   func(f *family.Family) { f.Type = "cluster/provider" },
		"same cookie": func(f *family.Family) { f.Cookie = provider().Cookie },
	} {
		e := engine()
		mutate(&e)
		if _, err := family.NewSet(provider(), e); err == nil {
			t.Errorf("%s: NewSet() = nil error", name)
		}
	}
	s, err := family.NewSet(provider(), engine())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.Types(), ","); got != "cluster/provider,stack/engine" {
		t.Errorf("Types() = %s", got)
	}
	if f, ok := s.ForType("stack/engine"); !ok || f.Name != "stack-engine" {
		t.Errorf("ForType(stack/engine) = %v, %v", f, ok)
	}
}

func TestCheck(t *testing.T) {
	s, err := family.NewSet(provider(), engine())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check("acme", "ghcr.io/acme/cluster/provider/k3s", "cluster-provider", 2); err != nil {
		t.Fatalf("a spoken version: %v", err)
	}
	tests := []struct {
		fam  string
		want string
		p    int
	}{
		{
			"cluster-provider",
			"ghcr.io/acme/cluster/provider/k3s serves cluster-provider protocol 3; acme speaks cluster-provider protocol 1 or 2",
			3,
		},
		{
			"cloud-pack",
			"ghcr.io/acme/cluster/provider/k3s serves cloud-pack protocol 1; acme does not speak cloud-pack " +
				"(it speaks cluster-provider, stack-engine)",
			1,
		},
	}
	for _, tt := range tests {
		err := s.Check("acme", "ghcr.io/acme/cluster/provider/k3s", tt.fam, tt.p)
		var m *family.MismatchError
		if !errors.As(err, &m) || !errors.Is(err, family.ErrMismatch) {
			t.Fatalf("Check(%s, %d) = %v; want a *MismatchError", tt.fam, tt.p, err)
		}
		if err.Error() != tt.want {
			t.Errorf("Check(%s, %d):\n got %s\nwant %s", tt.fam, tt.p, err, tt.want)
		}
	}
}
