// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package digest parses and computes the content digests that pin every
// artifact: "sha256:" followed by 64 lowercase hex characters. It is the only
// algorithm accepted; a lock that names another is an error, not a fallback.
package digest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
)

// Algorithm is the one digest algorithm a pin may use.
const Algorithm = "sha256"

// ErrInvalid reports a string that is not a well-formed sha256 digest.
var ErrInvalid = errors.New("invalid digest")

// Digest is a validated "sha256:<hex>" string.
type Digest string

// Parse validates s and returns it as a Digest.
func Parse(s string) (Digest, error) {
	alg, hexPart, ok := strings.Cut(s, ":")
	if !ok || alg != Algorithm {
		return "", fmt.Errorf("%w %q: want %s:<64 hex>", ErrInvalid, s, Algorithm)
	}
	if len(hexPart) != sha256.Size*2 || strings.ToLower(hexPart) != hexPart {
		return "", fmt.Errorf("%w %q: want 64 lowercase hex characters", ErrInvalid, s)
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", fmt.Errorf("%w %q: %w", ErrInvalid, s, err)
	}
	return Digest(s), nil
}

// Hex returns the digest without its algorithm prefix.
func (d Digest) Hex() string {
	_, h, _ := strings.Cut(string(d), ":")
	return h
}

func (d Digest) String() string { return string(d) }

// FromBytes returns the digest of b.
func FromBytes(b []byte) Digest {
	sum := sha256.Sum256(b)
	return Digest(Algorithm + ":" + hex.EncodeToString(sum[:]))
}

// FromReader returns the digest of everything r yields.
func FromReader(r io.Reader) (Digest, error) {
	v := NewVerifier()
	if _, err := io.Copy(v, r); err != nil {
		return "", err
	}
	return v.Digest(), nil
}

// Verifier accumulates a digest as bytes are written through it.
type Verifier struct{ h hash.Hash }

// NewVerifier returns an empty Verifier.
func NewVerifier() *Verifier { return &Verifier{h: sha256.New()} }

func (v *Verifier) Write(p []byte) (int, error) { return v.h.Write(p) }

// Digest returns the digest of everything written so far.
func (v *Verifier) Digest() Digest {
	return Digest(Algorithm + ":" + hex.EncodeToString(v.h.Sum(nil)))
}

// MismatchError reports content whose digest is not the one it was expected to have.
type MismatchError struct {
	Want, Got Digest
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("digest mismatch: want %s, got %s", e.Want, e.Got)
}
