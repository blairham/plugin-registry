// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package signature

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/blairham/plugin-registry/address"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
	"github.com/blairham/plugin-registry/source"
	"github.com/blairham/plugin-registry/version"
)

// ErrUntrusted reports an artifact with no signature a trust policy accepts.
var ErrUntrusted = errors.New("no trusted signature")

// Policy trusts keyless signatures for one namespace: the certificate's OIDC
// issuer must equal Issuer and its subject alternative name must match
// Identity. A signature is accepted only for the version it was made for: the
// identity must end in "@refs/tags/v<version>", and the certificate's source
// ref, when present, must be "refs/tags/v<version>".
type Policy struct {
	Namespace string
	Issuer    string
	Identity  string // a regular expression over the subject alternative name
}

// Key trusts signatures made with one public key, for one namespace. It is how
// developer mode's local signing key is trusted; a host only configures keys
// for sources that are local layouts.
type Key struct {
	Namespace string
	PEM       []byte
}

// Verifier implements the resolver's signature check.
type Verifier struct {
	// Root is the Sigstore trusted root keyless signatures chain to.
	Root     root.TrustedMaterial
	Policies []Policy
	Keys     []Key
}

// Verify finds the bundles attached to index and returns the signer of the
// first one a policy for a's namespace accepts.
func (v *Verifier) Verify(
	ctx context.Context,
	src source.Source,
	a address.Address,
	ver version.Version,
	index digest.Digest,
) (lock.Signer, error) {
	bundles, err := Bundles(ctx, src, index)
	if err != nil {
		return lock.Signer{}, err
	}
	sum, err := hex.DecodeString(index.Hex())
	if err != nil {
		return lock.Signer{}, err
	}
	var reasons []string
	for _, raw := range bundles {
		var b bundle.Bundle
		if err := b.UnmarshalJSON(raw); err != nil {
			reasons = append(reasons, "unreadable bundle: "+err.Error())
			continue
		}
		s, err := v.verifyEntity(&b, a, ver, sum)
		if err == nil {
			return s, nil
		}
		reasons = append(reasons, err.Error())
	}
	return lock.Signer{}, fmt.Errorf("%w for %s %s: %s", ErrUntrusted, a, ver, strings.Join(reasons, "; "))
}

// verifyEntity checks one signed entity against every policy and key for a's
// namespace.
func (v *Verifier) verifyEntity(
	e verify.SignedEntity,
	a address.Address,
	ver version.Version,
	sum []byte,
) (lock.Signer, error) {
	var reasons []string
	for _, p := range v.Policies {
		if p.Namespace != a.Namespace {
			continue
		}
		s, err := v.keyless(e, p, ver, sum)
		if err == nil {
			return s, nil
		}
		reasons = append(reasons, err.Error())
	}
	for _, k := range v.Keys {
		if k.Namespace != a.Namespace {
			continue
		}
		s, err := withKey(e, k, sum)
		if err == nil {
			return s, nil
		}
		reasons = append(reasons, err.Error())
	}
	if len(reasons) == 0 {
		return lock.Signer{}, fmt.Errorf("nothing is trusted for namespace %q", a.Namespace)
	}
	return lock.Signer{}, errors.New(strings.Join(reasons, "; "))
}

func (v *Verifier) keyless(e verify.SignedEntity, p Policy, ver version.Version, sum []byte) (lock.Signer, error) {
	if v.Root == nil {
		return lock.Signer{}, errors.New("no trusted root")
	}
	if _, err := regexp.Compile(p.Identity); err != nil {
		return lock.Signer{}, fmt.Errorf("trust policy identity: %w", err)
	}
	sv, err := verify.NewVerifier(v.Root, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return lock.Signer{}, err
	}
	id, err := verify.NewShortCertificateIdentity(p.Issuer, "", "", p.Identity)
	if err != nil {
		return lock.Signer{}, err
	}
	res, err := sv.Verify(
		e,
		verify.NewPolicy(verify.WithArtifactDigest(digest.Algorithm, sum), verify.WithCertificateIdentity(id)),
	)
	if err != nil {
		return lock.Signer{}, err
	}
	if res.Signature == nil || res.Signature.Certificate == nil {
		return lock.Signer{}, errors.New("verified without a certificate")
	}
	c := res.Signature.Certificate
	ref := "refs/tags/v" + ver.String()
	if !strings.HasSuffix(c.SubjectAlternativeName, "@"+ref) {
		return lock.Signer{}, fmt.Errorf("signed by %s, not from the tag %s", c.SubjectAlternativeName, ref)
	}
	if c.SourceRepositoryRef != "" && c.SourceRepositoryRef != ref {
		return lock.Signer{}, fmt.Errorf("signed from %s, not %s", c.SourceRepositoryRef, ref)
	}
	// c.Issuer is the OIDC issuer from the certificate's extensions; the
	// certificate's own issuer is the CA, which says nothing about who signed.
	return lock.Signer{Issuer: c.Issuer, Identity: c.SubjectAlternativeName}, nil
}
