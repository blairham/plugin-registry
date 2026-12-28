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
			s, err := v.verifyEntity(e, a.Namespace, signedFor(TagRef(ver)), sum[:]) //nolint:govet // the subtest's own err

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
	if _, err := v.verifyEntity(e, other.Namespace, signedFor(TagRef(ver)), sum[:]); err == nil {
		t.Fatal("a signature was accepted for a namespace with no trust policy")
	}
}

// TestKeylessFragment: a fragment may be signed from its own tag,
// "<name>/v<version>", and by the policy's fragment identity; a plugin keeps
// its repository's tag and the plugin identity only.
func TestKeylessFragment(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`)
	sum := sha256.Sum256(manifest)
	repo := `^https://github\.com/acme/[^/]+/\.github/workflows/`
	v := &Verifier{Root: vs, Policies: []Policy{{
		Namespace:        "acme",
		Issuer:           issuer,
		Identity:         repo + `publish-plugin\.yml@refs/tags/v`,
		FragmentIdentity: repo + `publish-(plugin|fragment)\.yml@refs/tags/`,
	}}}
	kafka, err := address.Parse("kind-compose/fragment/kafka", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	plugin, err := address.Parse("kind-compose/source/kafka", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	const (
		fragmentFlow = "https://github.com/acme/fragments/.github/workflows/publish-fragment.yml"
		pluginFlow   = "https://github.com/acme/fragments/.github/workflows/publish-plugin.yml"
	)
	tests := []struct {
		name, identity, version, want string // want "" means accepted
		addr                          address.Address
	}{
		{name: "its own tag", addr: kafka, identity: fragmentFlow + "@refs/tags/kafka/v3.7.1", version: "3.7.1"},
		{name: "its repository's tag", addr: kafka, identity: fragmentFlow + "@refs/tags/v0.2.0", version: "0.2.0"},
		{
			name: "the plugin workflow at its own tag", addr: kafka,
			identity: pluginFlow + "@refs/tags/kafka/v3.7.1", version: "3.7.1",
		},
		{
			name: "another fragment's tag", addr: kafka, identity: fragmentFlow + "@refs/tags/zookeeper/v3.7.1",
			version: "3.7.1", want: "not from refs/tags/v3.7.1 or refs/tags/kafka/v3.7.1",
		},
		{
			name: "its own tag, another version", addr: kafka, identity: fragmentFlow + "@refs/tags/kafka/v3.7.0",
			version: "3.7.1", want: "not from",
		},
		{
			// The policy's plugin identity is in the old form, ending at
			// "@refs/tags/v": it refuses, and says how to accept the plugin.
			name: "a plugin at its own tag, under an old-form entry", addr: plugin,
			identity: pluginFlow + "@refs/tags/kafka/v3.7.1",
			version:  "3.7.1", want: `namespace "acme" (issuer ` + issuer + `) has identity`,
		},
		{
			name: "a plugin at a module tag, under an old-form entry", addr: plugin,
			identity: pluginFlow + "@refs/tags/plugins/kafka/v3.7.1",
			version:  "3.7.1", want: `change the identity to end in "@refs/tags/"`,
		},
		{
			name: "a plugin by the fragment workflow", addr: plugin, identity: fragmentFlow + "@refs/tags/v3.7.1",
			version: "3.7.1", want: "SAN",
		},
		{
			name: "a fragment from a branch", addr: kafka, identity: fragmentFlow + "@refs/heads/main",
			version: "3.7.1", want: "SAN",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, serr := vs.Sign(tt.identity, issuer, manifest)
			if serr != nil {
				t.Fatal(serr)
			}
			ver, perr := version.Parse(tt.version)
			if perr != nil {
				t.Fatal(perr)
			}
			s, verr := v.verifyEntity(e, "acme", wantedFor(tt.addr, ver), sum[:])
			if tt.want == "" {
				if verr != nil {
					t.Fatalf("refused: %v", verr)
				}
				if s.Identity != tt.identity {
					t.Fatalf("signer = %+v", s)
				}
				return
			}
			if verr == nil {
				t.Fatalf("accepted %+v; want a refusal mentioning %q", s, tt.want)
			}
			if !strings.Contains(verr.Error(), tt.want) {
				t.Fatalf("refused for %v; want a reason mentioning %q", verr, tt.want)
			}
		})
	}
}

// TestKeylessPluginTag: under a policy whose identity accepts any tag, a
// plugin is accepted at its repository's tag, its own tag and a module tag
// naming it, and refused at a tag for another plugin or another version.
// The tag is checked by the code, not only by the identity.
func TestKeylessPluginTag(t *testing.T) {
	vs, err := ca.NewVirtualSigstore()
	if err != nil {
		t.Fatal(err)
	}
	index := []byte(`{"schemaVersion":2}`)
	sum := sha256.Sum256(index)
	v := &Verifier{Root: vs, Policies: []Policy{{
		Namespace: "acme",
		Issuer:    issuer,
		Identity:  `^https://github\.com/acme/[^/]+/\.github/workflows/release\.yml@refs/tags/`,
	}}}
	plugin, err := address.Parse("kind-compose/source/kafka", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	ver, err := version.Parse("3.7.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		ref      string
		accepted bool
	}{
		{"refs/tags/v3.7.1", true},
		{"refs/tags/kafka/v3.7.1", true},
		{"refs/tags/plugins/kafka/v3.7.1", true},
		{"refs/tags/a/b/kafka/v3.7.1", true},
		{"refs/tags/zookeeper/v3.7.1", false},
		{"refs/tags/plugins/zookeeper/v3.7.1", false},
		{"refs/tags/plugins/kafka/v3.7.0", false},
		{"refs/tags/plugins/xkafka/v3.7.1", false},
		{"refs/tags/plugins//kafka/v3.7.1", false},
		{"refs/heads/plugins/kafka/v3.7.1", false},
	} {
		e, serr := vs.Sign(workflow+"@"+tt.ref, issuer, index)
		if serr != nil {
			t.Fatal(serr)
		}
		_, verr := v.verifyEntity(e, "acme", wantedFor(plugin, ver), sum[:])
		if (verr == nil) != tt.accepted {
			t.Errorf("a plugin signed at %s: %v, want accepted %v", tt.ref, verr, tt.accepted)
		}
		if got := SignedFrom(plugin, ver, tt.ref); got != tt.accepted {
			t.Errorf("SignedFrom(%s) = %v, want %v", tt.ref, got, tt.accepted)
		}
	}
}

// TestFragmentsKeepTheirTags: a fragment is not accepted at a module tag;
// only its repository's tag and its own.
func TestFragmentsKeepTheirTags(t *testing.T) {
	kafka, err := address.Parse("kind-compose/fragment/kafka", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	ver, err := version.Parse("3.7.1")
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]bool{
		"refs/tags/v3.7.1":               true,
		"refs/tags/kafka/v3.7.1":         true,
		"refs/tags/plugins/kafka/v3.7.1": false,
	} {
		if got := SignedFrom(kafka, ver, ref); got != want {
			t.Errorf("SignedFrom(fragment, %s) = %v, want %v", ref, got, want)
		}
	}
}
