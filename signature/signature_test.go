// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package signature_test

import (
	"errors"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

type fixture struct {
	src  source.Target
	addr address.Address
	pub  []byte
	priv []byte
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	a, err := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	src, err := source.Open(t.Context(), source.LayoutScheme+t.TempDir(), a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{src: src, addr: a, priv: priv, pub: pub}
}

func (f *fixture) publish(t *testing.T, v string) ocispec.Descriptor {
	t.Helper()
	d, err := artifact.Publish(t.Context(), f.src, artifact.Config{
		Host: "chaos-lab", Kind: "provider", Name: "kind-compose", Version: v, Protocol: 1,
	}, []artifact.Binary{{Platform: artifact.Platform{OS: "linux", Architecture: "amd64"}, Data: []byte(v)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// sign signs the index d with the private key priv and attaches the bundle.
func (f *fixture) sign(t *testing.T, d ocispec.Descriptor, priv []byte) {
	t.Helper()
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
	if err := signature.Attach(t.Context(), f.src, d, b); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) verify(t *testing.T, v string, d ocispec.Descriptor, keys ...signature.Key) error {
	t.Helper()
	ver, err := version.Parse(v)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&signature.Verifier{Keys: keys}).Verify(t.Context(), f.src, f.addr, ver, digest.Digest(d.Digest))
	return err
}

func TestKeySignedRoundTrip(t *testing.T) {
	f := newFixture(t)
	d := f.publish(t, "0.7.0")
	f.sign(t, d, f.priv)

	ver, _ := version.Parse("0.7.0")
	s, err := (&signature.Verifier{Keys: []signature.Key{{Namespace: "acme", PEM: f.pub}}}).
		Verify(t.Context(), f.src, f.addr, ver, digest.Digest(d.Digest))
	if err != nil {
		t.Fatal(err)
	}
	if s.Issuer != signature.KeyIssuer || len(s.Identity) != len("sha256:")+64 {
		t.Fatalf("signer = %+v", s)
	}
}

func TestUnsignedIsRefused(t *testing.T) {
	f := newFixture(t)
	d := f.publish(t, "0.7.0")
	err := f.verify(t, "0.7.0", d, signature.Key{Namespace: "acme", PEM: f.pub})
	if !errors.Is(err, signature.ErrUnsigned) {
		t.Fatalf("Verify(unsigned) = %v; want ErrUnsigned", err)
	}
}

func TestAnotherKeyIsRefused(t *testing.T) {
	f := newFixture(t)
	d := f.publish(t, "0.7.0")
	otherPriv, _, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f.sign(t, d, otherPriv)
	err = f.verify(t, "0.7.0", d, signature.Key{Namespace: "acme", PEM: f.pub})
	if !errors.Is(err, signature.ErrUntrusted) {
		t.Fatalf("Verify(signed by another key) = %v; want ErrUntrusted", err)
	}
	// The trusted key for another namespace does not help either.
	f.sign(t, d, f.priv)
	if err = f.verify(
		t,
		"0.7.0",
		d,
		signature.Key{Namespace: "someone", PEM: f.pub},
	); !errors.Is(
		err,
		signature.ErrUntrusted,
	) {
		t.Fatalf("Verify(key for another namespace) = %v; want ErrUntrusted", err)
	}
	// With both bundles attached, the good one is found.
	if err = f.verify(t, "0.7.0", d, signature.Key{Namespace: "acme", PEM: f.pub}); err != nil {
		t.Fatalf("Verify with a good bundle among two = %v", err)
	}
}

func TestASignatureForOtherContentDoesNotTransfer(t *testing.T) {
	f := newFixture(t)
	signed := f.publish(t, "0.7.0")
	f.sign(t, signed, f.priv)
	unsigned := f.publish(t, "0.7.1")

	// Point 0.7.1's attachment tag at 0.7.0's attachment index, as anyone who
	// can push tags could. Every bundle listed there has 0.7.0 as its subject.
	att, err := f.src.Resolve(t.Context(), signature.Tag(digest.Digest(signed.Digest)))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.src.Tag(t.Context(), att, signature.Tag(digest.Digest(unsigned.Digest))); err != nil {
		t.Fatal(err)
	}
	err = f.verify(t, "0.7.1", unsigned, signature.Key{Namespace: "acme", PEM: f.pub})
	if !errors.Is(err, signature.ErrUnsigned) {
		t.Fatalf("Verify(0.7.1 via 0.7.0's signatures) = %v; want ErrUnsigned", err)
	}
}
