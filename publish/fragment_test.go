// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package publish_test

import (
	"errors"
	"testing"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/publish"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
)

func fragmentSetup(t *testing.T) (publish.FragmentOptions, signature.Key) {
	t.Helper()
	o, key := setup(t)
	a, err := address.Parse("kind-compose/fragment/kafka", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	dst, err := source.Open(t.Context(), source.LayoutScheme+t.TempDir(), a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return publish.FragmentOptions{
		Target: dst, Signer: o.Signer, Address: a, Version: o.Version, Files: []byte("kafka files"),
	}, key
}

func TestFragmentIsSignedAndVerifies(t *testing.T) {
	o, key := fragmentSetup(t)
	d, err := publish.Fragment(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	v := &signature.Verifier{Keys: []signature.Key{key}}
	if _, err = v.Verify(t.Context(), o.Target, o.Address, o.Version, digest.Digest(d.Digest)); err != nil {
		t.Fatalf("published fragment does not verify: %v", err)
	}
}

func TestFragmentResumesOnlyTheSameContent(t *testing.T) {
	o, key := fragmentSetup(t)
	signer := o.Signer
	o.Signer = failingSigner{}
	if _, err := publish.Fragment(t.Context(), o); err == nil {
		t.Fatal("a failed signature reported success")
	}
	// Run again with the same files: it signs what is there.
	o.Signer = signer
	d, err := publish.Fragment(t.Context(), o)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	v := &signature.Verifier{Keys: []signature.Key{key}}
	if _, err = v.Verify(t.Context(), o.Target, o.Address, o.Version, digest.Digest(d.Digest)); err != nil {
		t.Fatalf("resumed fragment does not verify: %v", err)
	}
	// Different files at the same version are refused.
	o.Files = []byte("other files")
	if _, err = publish.Fragment(t.Context(), o); !errors.Is(err, artifact.ErrExists) {
		t.Fatalf("re-publish with other content = %v", err)
	}
}

func TestFragmentRefusesAPluginAddress(t *testing.T) {
	o, _ := fragmentSetup(t)
	p, _ := setup(t)
	o.Address = p.Address
	if _, err := publish.Fragment(t.Context(), o); err == nil {
		t.Fatal("published a fragment at a provider address")
	}
}
