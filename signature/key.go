// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package signature

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	protocommon "github.com/sigstore/protobuf-specs/gen/pb-go/common/v1"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/sign"
	"github.com/sigstore/sigstore-go/pkg/verify"
	"github.com/sigstore/sigstore/pkg/cryptoutils"
	sigsig "github.com/sigstore/sigstore/pkg/signature"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
)

// KeyIssuer is the Signer.Issuer recorded for a key-signed artifact.
const KeyIssuer = "key"

// GenerateKey returns a new ECDSA P-256 key pair as PEM: developer mode's
// local signing key.
func GenerateKey() (private, public []byte, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, nil, err
	}
	pub, err := cryptoutils.MarshalPublicKeyToPEM(k.Public())
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), pub, nil
}

// keypair is a sign.Keypair over a stored ECDSA P-256 key.
type keypair struct {
	priv *ecdsa.PrivateKey
	hint []byte
}

// LoadKeypair reads a PEM private key written by GenerateKey.
func LoadKeypair(privatePEM []byte) (sign.Keypair, error) {
	blk, _ := pem.Decode(privatePEM)
	if blk == nil {
		return nil, errors.New("signing key: not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("signing key: want ECDSA P-256")
	}
	fp, err := fingerprint(ec.Public())
	if err != nil {
		return nil, err
	}
	return &keypair{priv: ec, hint: []byte(base64.StdEncoding.EncodeToString(fp))}, nil
}

func (k *keypair) GetHashAlgorithm() protocommon.HashAlgorithm {
	return protocommon.HashAlgorithm_SHA2_256
}

func (k *keypair) GetSigningAlgorithm() protocommon.PublicKeyDetails {
	return protocommon.PublicKeyDetails_PKIX_ECDSA_P256_SHA_256
}
func (k *keypair) GetHint() []byte                { return k.hint }
func (k *keypair) GetKeyAlgorithm() string        { return "ECDSA" }
func (k *keypair) GetPublicKey() crypto.PublicKey { return k.priv.Public() }

func (k *keypair) GetPublicKeyPem() (string, error) {
	b, err := cryptoutils.MarshalPublicKeyToPEM(k.priv.Public())
	return string(b), err
}

func (k *keypair) SignData(_ context.Context, data []byte) ([]byte, []byte, error) {
	sum := sha256.Sum256(data)
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, sum[:])
	return sig, sum[:], err
}

// SignBundle signs artifact (the bytes of a plugin's image index) with kp and
// returns the Sigstore bundle as JSON, ready for Attach.
func SignBundle(ctx context.Context, kp sign.Keypair, artifact []byte) ([]byte, error) {
	b, err := sign.Bundle(&sign.PlainData{DataReader: bytes.NewReader(artifact)}, kp, sign.BundleOptions{Context: ctx})
	if err != nil {
		return nil, err
	}
	return protojson.Marshal(b)
}

func fingerprint(pub crypto.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return sum[:], nil
}

// withKey verifies e as signed by k over the artifact digest sum.
func withKey(e verify.SignedEntity, k Key, sum []byte) (lock.Signer, error) {
	pub, err := cryptoutils.UnmarshalPEMToPublicKey(k.PEM)
	if err != nil {
		return lock.Signer{}, fmt.Errorf("trusted key: %w", err)
	}
	sv, err := sigsig.LoadVerifier(pub, crypto.SHA256)
	if err != nil {
		return lock.Signer{}, err
	}
	trusted := root.NewTrustedPublicKeyMaterial(func(string) (root.TimeConstrainedVerifier, error) {
		return root.NewExpiringKey(sv, time.Time{}, time.Time{}), nil
	})
	v, err := verify.NewVerifier(trusted, verify.WithNoObserverTimestamps())
	if err != nil {
		return lock.Signer{}, err
	}
	if _, err = v.Verify(
		e,
		verify.NewPolicy(verify.WithArtifactDigest(digest.Algorithm, sum), verify.WithKey()),
	); err != nil {
		return lock.Signer{}, err
	}
	fp, err := fingerprint(pub)
	if err != nil {
		return lock.Signer{}, err
	}
	return lock.Signer{Issuer: KeyIssuer, Identity: digest.Algorithm + ":" + fmt.Sprintf("%x", fp)}, nil
}

// ParsePublicKey reads a PEM public key, as GenerateKey writes it.
func ParsePublicKey(pemBytes []byte) (crypto.PublicKey, error) {
	return cryptoutils.UnmarshalPEMToPublicKey(pemBytes)
}
