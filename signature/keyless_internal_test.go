// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package signature

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/testing/ca"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/version"
)

const (
	issuer   = "https://token.actions.githubusercontent.com"
	workflow = "https://github.com/acme/kind-compose-provider/.github/workflows/release.yml"
)

// TestKeyless signs with an in-process Sigstore (a CA, a transparency log and
// the trusted material for both) and checks the identity rules.
func TestKeyless(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	index := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json"}`)
	sum := sha256.Sum256(index)
	a, err := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	v := &Verifier{Root: vs, Policies: []Policy{{
		Namespace: "acme",
		Issuer:    issuer,
		Identity:  `^https://github\.com/acme/[^/]+/\.github/workflows/release\.yml@refs/tags/v`,
	}}}

	tests := []struct {
		name, identity, issuer, version, artifact, want string // want "" means accepted
	}{
		{
			name:     "the release workflow at the version's tag",
			identity: workflow + "@refs/tags/v0.7.0",
			issuer:   issuer,
			version:  "0.7.0",
		},
		{
			name:     "a different version's tag",
			identity: workflow + "@refs/tags/v0.7.0",
			issuer:   issuer,
			version:  "0.7.1",
			want:     "not from refs/tags/v0.7.1",
		},
		{name: "a branch", identity: workflow + "@refs/heads/main", issuer: issuer, version: "0.7.0", want: "SAN"},
		{
			name:     "another issuer",
			identity: workflow + "@refs/tags/v0.7.0",
			issuer:   "https://issuer.example.dev",
			version:  "0.7.0",
			want:     "issuer",
		},
		{
			name:     "another owner",
			identity: "https://github.com/evil/kind-compose-provider/.github/workflows/release.yml@refs/tags/v0.7.0",
			issuer:   issuer,
			version:  "0.7.0",
			want:     "SAN",
		},
		{
			name:     "another artifact",
			identity: workflow + "@refs/tags/v0.7.0",
			issuer:   issuer,
			version:  "0.7.0",
			artifact: "other bytes",
			want:     "verif",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signed := index
			if tt.artifact != "" {
				signed = []byte(tt.artifact)
			}
			e, serr := vs.Sign(tt.identity, tt.issuer, signed)
			if serr != nil {
				t.Fatal(serr)
			}
			ver, perr := version.Parse(tt.version)
			if perr != nil {
				t.Fatal(perr)
			}
			s, err := v.verifyEntity(e, a.Namespace, TagRef(ver), sum[:]) //nolint:govet // the subtest's own err

			if tt.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				if s.Issuer != issuer || s.Identity != tt.identity {
					t.Fatalf("signer = %+v", s)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted %+v; want a refusal mentioning %q", s, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("refused for %v; want a reason mentioning %q", err, tt.want)
			}
		})
	}

	// Nothing trusted for the namespace: refused, whatever the signature.
	e, err := vs.Sign(workflow+"@refs/tags/v0.7.0", issuer, index)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "someone"})
	ver, _ := version.Parse("0.7.0")
	if _, err := v.verifyEntity(e, other.Namespace, TagRef(ver), sum[:]); err == nil {
		t.Fatal("a signature was accepted for a namespace with no trust policy")
	}
}
