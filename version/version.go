// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package version parses plugin versions and constraints, and picks the version
// a constraint resolves to.
//
// A version is spelled one way: X.Y.Z, optionally with a pre-release
// (1.2.0-rc.1). No leading "v" (1.2.0 and v1.2.0 would be two tags for one
// version) and no "+build" (not a legal OCI tag character). A registry tag
// that is not a version, such as a signature tag, is skipped, not an error.
package version

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// ErrInvalid reports a malformed version or constraint.
var ErrInvalid = errors.New("invalid version")

// ErrNoMatch reports that no available version satisfies a constraint.
var ErrNoMatch = errors.New("no version matches")

// Version is a parsed X.Y.Z[-pre] version.
type Version struct{ v *semver.Version }

// Parse reads a version in its one accepted spelling.
func Parse(s string) (Version, error) {
	if strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		return Version{}, fmt.Errorf("%w %q: write it without the leading v", ErrInvalid, s)
	}
	if strings.Contains(s, "+") {
		return Version{}, fmt.Errorf("%w %q: build metadata (+...) is not allowed", ErrInvalid, s)
	}
	v, err := semver.StrictNewVersion(s)
	if err != nil {
		return Version{}, fmt.Errorf("%w %q: want X.Y.Z", ErrInvalid, s)
	}
	return Version{v: v}, nil
}

func (v Version) String() string { return v.v.String() }

// Compare returns -1, 0 or 1 as v is lower than, equal to or higher than o.
func (v Version) Compare(o Version) int { return v.v.Compare(o.v) }

// Prerelease reports whether v is a pre-release.
func (v Version) Prerelease() bool { return v.v.Prerelease() != "" }

// Constraint is what a config asks for: an exact version, a range, or latest.
type Constraint struct {
	c      *semver.Constraints
	raw    string
	latest bool
}

// ParseConstraint reads a constraint. "latest" means the highest release.
func ParseConstraint(s string) (Constraint, error) {
	s = strings.TrimSpace(s)
	if s == "latest" {
		return Constraint{raw: s, latest: true}, nil
	}
	if s == "" {
		return Constraint{}, fmt.Errorf("%w: empty constraint", ErrInvalid)
	}
	if strings.ContainsAny(s, "v+") {
		return Constraint{}, fmt.Errorf("%w constraint %q: versions are written X.Y.Z, without v or +build", ErrInvalid, s)
	}
	c, err := semver.NewConstraint(s)
	if err != nil {
		return Constraint{}, fmt.Errorf("%w constraint %q: %w", ErrInvalid, s, err)
	}
	return Constraint{raw: s, c: c}, nil
}

func (c Constraint) String() string { return c.raw }

// Allows reports whether v satisfies c. "latest" allows every release and no
// pre-release; a range allows a pre-release only when the range names one.
func (c Constraint) Allows(v Version) bool {
	if c.latest {
		return !v.Prerelease()
	}
	return c.c.Check(v.v)
}

// Select returns the highest version among tags that c allows and usable
// accepts. usable is how the caller adds its own rule, such as "published for
// every platform the lock covers"; nil accepts every version. Tags that are
// not versions are ignored.
func Select(tags []string, c Constraint, usable func(Version) bool) (Version, error) {
	var candidates []Version
	for _, t := range tags {
		v, err := Parse(t)
		if err != nil {
			continue
		}
		if c.Allows(v) {
			candidates = append(candidates, v)
		}
	}
	if len(candidates) == 0 {
		return Version{}, fmt.Errorf("%w %q", ErrNoMatch, c)
	}
	slices.SortFunc(candidates, func(a, b Version) int { return b.Compare(a) })
	for _, v := range candidates {
		if usable == nil || usable(v) {
			return v, nil
		}
	}
	return Version{}, fmt.Errorf(
		"%w %q: %d version(s) match, none usable (highest %s)",
		ErrNoMatch,
		c,
		len(candidates),
		candidates[0],
	)
}
