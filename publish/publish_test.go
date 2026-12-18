// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package publish_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/artifact"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/publish"
	"github.com/blairham/plugin-registry/signature"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

type failingSigner struct{}

func (failingSigner) Sign(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("fulcio unavailable")
}

func setup(t *testing.T) (publish.Options, signature.Key) {
	t.Helper()
	a, err := address.Parse("chaos-lab/provider/kind-compose", address.Defaults{Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	dst, err := source.Open(t.Context(), source.LayoutScheme+t.TempDir(), a.Repository(), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := signature.LoadKeypair(priv)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := version.Parse("0.7.0")
	p, _ := artifact.ParsePlatform("linux/amd64")
	return publish.Options{
		Target:   dst,
		Signer:   signature.KeySigner{Keypair: kp},
		Address:  a,
		Version:  v,
		Protocol: 2,
		Binaries: []artifact.Binary{{Platform: p, Data: []byte("binary")}},
	}, signature.Key{Namespace: "acme", PEM: pub}
}

func verify(t *testing.T, o publish.Options, key signature.Key, d digest.Digest) error {
	t.Helper()
	_, err := (&signature.Verifier{Keys: []signature.Key{key}}).Verify(t.Context(), o.Target, o.Address, o.Version, d)
	return err
}

func TestPublishSigns(t *testing.T) {
	o, key := setup(t)
	d, err := publish.Publish(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if err = verify(t, o, key, digest.Digest(d.Digest)); err != nil {
		t.Fatalf("published version does not verify: %v", err)
	}
}

func TestASigningFailureCanBeResumed(t *testing.T) {
	o, key := setup(t)
	signer := o.Signer
	o.Signer = failingSigner{}
	d, err := publish.Publish(t.Context(), o)
	if err == nil || !strings.Contains(err.Error(), "pushed but unsigned") {
		t.Fatalf("Publish with a failing signer = %v", err)
	}
	if err = verify(t, o, key, digest.Digest(d.Digest)); !errors.Is(err, signature.ErrUnsigned) {
		t.Fatalf("after a failed signing: %v; want ErrUnsigned", err)
	}

	// The same binaries again: signs what is there.
	o.Signer = signer
	again, err := publish.Publish(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if again.Digest != d.Digest {
		t.Fatalf("resume produced %s; want %s", again.Digest, d.Digest)
	}
	if err = verify(t, o, key, digest.Digest(d.Digest)); err != nil {
		t.Fatal(err)
	}

	// Different binaries under the same version: refused.
	o.Binaries[0].Data = []byte("other binary")
	if _, err = publish.Publish(t.Context(), o); !errors.Is(err, artifact.ErrExists) {
		t.Fatalf("Publish over an existing version = %v; want ErrExists", err)
	}
}

func TestParsePlatform(t *testing.T) {
	for _, s := range []string{"windows/amd64", "linux", "linux/", "linux/amd64/v8"} {
		if _, err := artifact.ParsePlatform(s); err == nil {
			t.Errorf("ParsePlatform(%q) accepted", s)
		}
	}
	if p, err := artifact.ParsePlatform("darwin/arm64"); err != nil || p.String() != "darwin/arm64" {
		t.Errorf("ParsePlatform(darwin/arm64) = %v, %v", p, err)
	}
}
