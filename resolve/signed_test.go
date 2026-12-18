// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package resolve_test

import (
	"errors"
	"testing"

	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/trustroot"
)

// TestResolveWithRealVerification runs the resolver with the real verifier:
// a signed version pins, an unsigned one does not.
func TestResolveWithRealVerification(t *testing.T) {
	f := newFixture(t)
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	tr, err := trustroot.Default()
	if err != nil {
		t.Fatal(err)
	}
	f.r.Verifier = &signature.Verifier{Root: tr, Keys: []signature.Key{{Namespace: "acme", PEM: pub}}}

	d := f.publish(t, "0.7.0", linux)
	l := lock.New(linux.String())
	if _, err = f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); !errors.Is(err, signature.ErrUnsigned) {
		t.Fatalf("Ensure(unsigned) = %v; want ErrUnsigned", err)
	}

	kp, err := signature.LoadKeypair(priv)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := content.FetchAll(t.Context(), f.src, d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := signature.SignBundle(t.Context(), kp, idx)
	if err != nil {
		t.Fatal(err)
	}
	if err = signature.Attach(t.Context(), f.src, d, b); err != nil {
		t.Fatal(err)
	}
	if _, err = f.r.Ensure(t.Context(), l, f.req(t, "^0.7"), false); err != nil {
		t.Fatalf("Ensure(signed) = %v", err)
	}
	if s := l.Plugins[f.addr.String()].Signer; s.Issuer != signature.KeyIssuer {
		t.Fatalf("signer = %+v", s)
	}
}
