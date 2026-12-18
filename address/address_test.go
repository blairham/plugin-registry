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
