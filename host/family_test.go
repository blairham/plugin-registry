// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/family"
	"github.com/blairham/plugin-registry/host"
)

const (
	neutral     = "cluster/provider/k3s"
	neutralRepo = "acme/cluster/provider/k3s"
)

func clusterProvider() family.Family {
	return family.Family{
		Name:      "cluster-provider",
		Type:      "cluster/provider",
		Protocols: []int{1, 2},
		Cookie:    family.Cookie{Key: "ACME_CLUSTER_PROVIDER", Value: "cluster-provider"},
	}
}

func k3s(fam string, protocol int) artifact.Config {
	return artifact.Config{
		Host: "cluster", Kind: "provider", Name: "k3s", Family: fam, Version: "1.0.0", Protocol: protocol,
	}
}

// neutralFixture is a host that speaks the cluster-provider family and
// requires k3s from it.
func neutralFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t, layoutMirror(t))
	f.h.Families = []family.Family{clusterProvider()}
	f.h.Requires = map[string]string{neutral: "^1"}
	return f
}

func TestHostNeutralPluginResolves(t *testing.T) {
	f := neutralFixture(t)
	f.publishAt(t, neutralRepo, k3s("cluster-provider", 2), "k3s")
	p, err := f.h.Plugin(t.Context(), neutral)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(f.h.Cache.Dir, "acme", "cluster-provider", "k3s", "1.0.0", "k3s-provider")
	if p != want {
		t.Fatalf("Plugin = %s, want %s", p, want)
	}
	// Any host that speaks the family runs it: the address names no host.
	f.h.Name = "kind-compose"
	if _, err = f.h.Plugin(t.Context(), neutral); err != nil {
		t.Fatalf("another host that speaks the family: %v", err)
	}
}

func TestFamilyMismatchNamesBothSides(t *testing.T) {
	tests := map[string]struct {
		want string
		cfg  artifact.Config
	}{
		"protocol the host does not speak": {
			cfg:  k3s("cluster-provider", 3),
			want: "serves cluster-provider protocol 3; chaos-lab speaks cluster-provider protocol 1 or 2",
		},
		"another family under the type": {
			cfg:  k3s("cluster-addon", 1),
			want: "serves cluster-addon protocol 1; chaos-lab does not speak cluster-addon (it speaks cluster-provider)",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := neutralFixture(t)
			f.publishAt(t, neutralRepo, tt.cfg, "k3s")
			_, err := f.h.Plugin(t.Context(), neutral)
			var m *family.MismatchError
			if !errors.Is(err, host.ErrIncompatible) || !errors.As(err, &m) {
				t.Fatalf("Plugin = %v; want ErrIncompatible and a *family.MismatchError", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Plugin = %v; want it to say %q", err, tt.want)
			}
		})
	}
}

// A host that registered no family for a type refuses the address before
// it resolves anything.
func TestUnspokenTypeIsRefusedBeforeResolving(t *testing.T) {
	f := neutralFixture(t)
	f.h.Families = nil
	_, err := f.h.Plugin(t.Context(), neutral)
	if !errors.Is(err, host.ErrIncompatible) || !strings.Contains(err.Error(), "chaos-lab speaks chaos-lab/provider") {
		t.Fatalf("Plugin = %v; want ErrIncompatible naming what chaos-lab speaks", err)
	}
}

// A family registered for a host's own type takes over its older plugins:
// they declare no family, and the family's versions decide.
func TestFamilyForAnOlderType(t *testing.T) {
	fam := family.Family{
		Name: "chaos-lab-provider", Type: "chaos-lab/provider", Protocols: []int{1, 2, 3},
		Cookie: family.Cookie{Key: "CHAOSLAB_PROVIDER_PLUGIN", Value: "chaoslab-provider"},
	}
	f := newFixture(t, layoutMirror(t))
	f.h.Families = []family.Family{fam}
	f.h.Protocols = nil
	f.publish(t, provider(3), "x")
	if _, err := f.h.Plugin(t.Context(), short); err != nil {
		t.Fatalf("protocol 3 of a family that speaks 1-3: %v", err)
	}

	f = newFixture(t, layoutMirror(t))
	fam.Protocols = []int{3}
	f.h.Families = []family.Family{fam}
	f.publish(t, provider(2), "x")
	var m *family.MismatchError
	if _, err := f.h.Plugin(t.Context(), short); !errors.As(err, &m) {
		t.Fatalf("protocol 2 of a family that speaks 3: %v; want a *family.MismatchError", err)
	}
}

func TestInvalidFamilyIsReported(t *testing.T) {
	f := neutralFixture(t)
	bad := clusterProvider()
	bad.Protocols = nil
	f.h.Families = []family.Family{bad}
	if _, err := f.h.Plugin(t.Context(), neutral); err == nil || !strings.Contains(err.Error(), "no protocol versions") {
		t.Fatalf("Plugin = %v; want the invalid family reported", err)
	}
}
