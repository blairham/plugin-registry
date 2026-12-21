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
// identity must end in "@<ref>", and the certificate's source ref, when
// present, must equal that ref, for one of the refs TagRefs accepts.
type Policy struct {
	Namespace string
	Issuer    string
	Identity  string // a regular expression over the subject alternative name
	// FragmentIdentity, when set, is matched instead of Identity for a
	// fragment, so a fragment may be signed by a workflow a plugin may not.
	FragmentIdentity string
}

// FragmentKind is the address kind of a fragment.
const FragmentKind = "fragment"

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

// TagRef is the git ref a plugin version must be signed from.
func TagRef(v version.Version) string { return "refs/tags/v" + v.String() }

// TagRefs are the git refs a version of a may be signed from: its repository's
// release tag, and for a fragment also its own tag, "<name>/v<version>" (Go's
// convention for a module in a subdirectory), so one repository can publish
// several fragments, each with its own versions.
func TagRefs(a address.Address, v version.Version) []string {
	refs := []string{TagRef(v)}
	if a.Kind == FragmentKind {
		refs = append(refs, "refs/tags/"+a.Name+"/v"+v.String())
	}
	return refs
}

// Verify checks the bundles attached to a plugin's index or a fragment's
// manifest: they must be signed from one of the tags TagRefs gives for ver.
func (v *Verifier) Verify(
	ctx context.Context,
	src source.Source,
	a address.Address,
	ver version.Version,
	index digest.Digest,
) (lock.Signer, error) {
	s, err := v.verify(ctx, src, a.Namespace, wanted{refs: TagRefs(a, ver), fragment: a.Kind == FragmentKind}, index)
	if err != nil {
		return lock.Signer{}, fmt.Errorf("%s %s: %w", a, ver, err)
	}
	return s, nil
}

// wanted is what a signature must have been made for: one of refs, and a
// fragment or not, which picks the policy's identity.
type wanted struct {
	refs     []string
	fragment bool
}

// VerifyRef finds the bundles attached to subject and returns the signer of the
// first one a policy or key for namespace accepts. A keyless signature must
// have been made from ref: its identity must end in "@"+ref, and the
// certificate's source ref, when present, must equal ref.
func (v *Verifier) VerifyRef(
	ctx context.Context,
	src source.Source,
	namespace, ref string,
	subject digest.Digest,
) (lock.Signer, error) {
	return v.verify(ctx, src, namespace, signedFor(ref), subject)
}

func signedFor(ref string) wanted { return wanted{refs: []string{ref}} }

func (v *Verifier) verify(
	ctx context.Context,
	src source.Source,
	namespace string,
	want wanted,
	subject digest.Digest,
) (lock.Signer, error) {
	bundles, err := Bundles(ctx, src, subject)
	if err != nil {
		return lock.Signer{}, err
	}
	sum, err := hex.DecodeString(subject.Hex())
	if err != nil {
		return lock.Signer{}, err
	}
	var reasons []string
	for _, raw := range bundles {
		var b bundle.Bundle
		if uerr := b.UnmarshalJSON(raw); uerr != nil {
			reasons = append(reasons, "unreadable bundle: "+uerr.Error())
			continue
		}
		s, verr := v.verifyEntity(&b, namespace, want, sum)
		if verr == nil {
			return s, nil
		}
		reasons = append(reasons, verr.Error())
	}
	return lock.Signer{}, fmt.Errorf("%w: %s", ErrUntrusted, strings.Join(reasons, "; "))
}

// verifyEntity checks one signed entity against every policy and key for
// namespace.
func (v *Verifier) verifyEntity(e verify.SignedEntity, namespace string, want wanted, sum []byte) (lock.Signer, error) {
	var reasons []string
	for _, p := range v.Policies {
		if p.Namespace != namespace {
			continue
		}
		s, err := v.keyless(e, p, want, sum)
		if err == nil {
			return s, nil
		}
		reasons = append(reasons, err.Error())
	}
	for _, k := range v.Keys {
		if k.Namespace != namespace {
			continue
		}
		s, err := withKey(e, k, sum)
		if err == nil {
			return s, nil
		}
		reasons = append(reasons, err.Error())
	}
	if len(reasons) == 0 {
		return lock.Signer{}, fmt.Errorf("nothing is trusted for namespace %q", namespace)
	}
	return lock.Signer{}, errors.New(strings.Join(reasons, "; "))
}

func (v *Verifier) keyless(e verify.SignedEntity, p Policy, want wanted, sum []byte) (lock.Signer, error) {
	if v.Root == nil {
		return lock.Signer{}, errors.New("no trusted root")
	}
	identity := p.Identity
	if want.fragment && p.FragmentIdentity != "" {
		identity = p.FragmentIdentity
	}
	if _, err := regexp.Compile(identity); err != nil {
		return lock.Signer{}, fmt.Errorf("trust policy identity: %w", err)
	}
	sv, err := verify.NewVerifier(v.Root, verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return lock.Signer{}, err
	}
	id, err := verify.NewShortCertificateIdentity(p.Issuer, "", "", identity)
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
	ref := ""
	for _, r := range want.refs {
		if strings.HasSuffix(c.SubjectAlternativeName, "@"+r) {
			ref = r
			break
		}
	}
	if ref == "" {
		return lock.Signer{}, fmt.Errorf(
			"signed by %s, not from %s",
			c.SubjectAlternativeName,
			strings.Join(want.refs, " or "),
		)
	}
	if c.SourceRepositoryRef != "" && c.SourceRepositoryRef != ref {
		return lock.Signer{}, fmt.Errorf("signed from %s, not %s", c.SourceRepositoryRef, ref)
	}
	// c.Issuer is the OIDC issuer from the certificate's extensions; the
	// certificate's own issuer is the CA, which says nothing about who signed.
	return lock.Signer{Issuer: c.Issuer, Identity: c.SubjectAlternativeName}, nil
}
