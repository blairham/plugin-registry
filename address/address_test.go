// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package address_test

import (
	"errors"
	"testing"

	"github.com/blairham/plugin-registry/address"
)

func TestParse(t *testing.T) {
	d := address.Defaults{Namespace: "blairham"}
	tests := []struct {
		in, want string // want "" means an error
	}{
		{"chaos-lab/provider/kind-compose", "ghcr.io/blairham/chaos-lab/provider/kind-compose"},
		{"acme/chaos-lab/provider/k3s", "ghcr.io/acme/chaos-lab/provider/k3s"},
		{
			"registry.example.dev/acme/kind-compose/provider/kind-aws",
			"registry.example.dev/acme/kind-compose/provider/kind-aws",
		},
		{"localhost:5000/acme/chaos-lab/scenario/hard-kill", "localhost:5000/acme/chaos-lab/scenario/hard-kill"},
		{"chaos-lab/provider", ""},
		{"Chaos-Lab/provider/kind-compose", ""},
		{"chaos-lab/provider/kind--compose", ""},
		{"chaos-lab/provider/-x", ""},
		{"ghcr.io/chaos-lab/provider/kind-compose", ""}, // a registry needs a namespace after it
		{"a/b/c/d/e/f", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			a, err := address.Parse(tt.in, d)
			if tt.want == "" {
				if !errors.Is(err, address.ErrInvalid) {
					t.Fatalf("Parse(%q) = %v, %v; want ErrInvalid", tt.in, a, err)
				}
				return
			}
			if err != nil || a.String() != tt.want {
				t.Fatalf("Parse(%q) = %q, %v; want %q", tt.in, a, err, tt.want)
			}
		})
	}
}

func TestShortFormNeedsADefaultNamespace(t *testing.T) {
	if _, err := address.Parse(
		"chaos-lab/provider/kind-compose",
		address.Defaults{},
	); !errors.Is(
		err,
		address.ErrInvalid,
	) {
		t.Fatalf("err = %v; want ErrInvalid", err)
	}
}

func TestRepository(t *testing.T) {
	a, err := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "blairham"})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Repository(); got != "blairham/chaos-lab/provider/kind-compose" {
		t.Fatalf("Repository() = %q", got)
	}
}

func TestParseHostNeutral(t *testing.T) {
	d := address.Defaults{
		Namespace: "blairham",
		Types:     []string{"cluster/provider", "stack/engine", "cloud/aws/service"},
	}
	tests := []struct {
		in, want, typ string // want "" means an error
	}{
		{"cluster/provider/k3s", "ghcr.io/blairham/cluster/provider/k3s", "cluster/provider"},
		{"stack/engine/k8s-rigging", "ghcr.io/blairham/stack/engine/k8s-rigging", "stack/engine"},
		{"cloud/aws/service/s3", "ghcr.io/blairham/cloud/aws/service/s3", "cloud/aws/service"},
		{"acme/cloud/aws/service/s3", "ghcr.io/acme/cloud/aws/service/s3", "cloud/aws/service"},
		{"acme/cluster/provider/k3s", "ghcr.io/acme/cluster/provider/k3s", "cluster/provider"},
		{
			"registry.example.dev:5000/acme/cloud/aws/service/s3",
			"registry.example.dev:5000/acme/cloud/aws/service/s3",
			"cloud/aws/service",
		},
		// Older addresses read exactly as they always have.
		{"chaos-lab/provider/kind-compose", "ghcr.io/blairham/chaos-lab/provider/kind-compose", "chaos-lab/provider"},
		{"acme/chaos-lab/provider/k3s", "ghcr.io/acme/chaos-lab/provider/k3s", "chaos-lab/provider"},
		{"acme/gcp/x/y/z", "", ""}, // a type no family registered
		{"engine/k8s-rigging", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			a, err := address.Parse(tt.in, d)
			if tt.want == "" {
				if !errors.Is(err, address.ErrInvalid) {
					t.Fatalf("Parse(%q) = %v, %v; want ErrInvalid", tt.in, a, err)
				}
				return
			}
			if err != nil || a.String() != tt.want || a.Type() != tt.typ {
				t.Fatalf("Parse(%q) = %q type %q, %v; want %q type %q", tt.in, a, a.Type(), err, tt.want, tt.typ)
			}
		})
	}
}

// Without its type registered, a four-segment address is namespace-qualified,
// as it always was; registering the type is what makes it short.
func TestFourSegmentsNeedTheTypeRegistered(t *testing.T) {
	a, err := address.Parse("cloud/aws/service/s3", address.Defaults{Namespace: "blairham"})
	if err != nil || a.Namespace != "cloud" || a.Type() != "aws/service" {
		t.Fatalf("unregistered: %+v, %v; want namespace cloud, type aws/service", a, err)
	}
	a, err = address.Parse("cloud/aws/service/s3", address.Defaults{
		Namespace: "blairham", Types: []string{"cloud/aws/service"},
	})
	if err != nil || a.Namespace != "blairham" || a.Type() != "cloud/aws/service" {
		t.Fatalf("registered: %+v, %v; want namespace blairham, type cloud/aws/service", a, err)
	}
}

func TestAmbiguousAddressIsRefused(t *testing.T) {
	_, err := address.Parse("a/b/c/d", address.Defaults{Namespace: "x", Types: []string{"a/b/c", "b/c"}})
	if !errors.Is(err, address.ErrInvalid) {
		t.Fatalf("err = %v; want ErrInvalid", err)
	}
}

func TestParseQualified(t *testing.T) {
	for in, want := range map[string]string{
		"acme/cloud/aws/service/s3":             "ghcr.io/acme/cloud/aws/service/s3",
		"acme/chaos-lab/provider/k3s":           "ghcr.io/acme/chaos-lab/provider/k3s",
		"localhost:5000/acme/stack/engine/rigs": "localhost:5000/acme/stack/engine/rigs",
	} {
		a, err := address.ParseQualified(in)
		if err != nil || a.String() != want {
			t.Errorf("ParseQualified(%q) = %q, %v; want %q", in, a, err, want)
		}
	}
	if _, err := address.ParseQualified("cluster/provider"); !errors.Is(err, address.ErrInvalid) {
		t.Errorf("a namespace and a one-segment type: err = %v; want ErrInvalid", err)
	}
}

func TestShort(t *testing.T) {
	a, err := address.ParseQualified("acme/cloud/aws/service/s3")
	if err != nil || a.Short() != "cloud/aws/service/s3" || a.Repository() != "acme/cloud/aws/service/s3" {
		t.Fatalf("%+v, %v", a, err)
	}
}
