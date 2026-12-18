// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package address parses plugin addresses:
//
//	[<registry>/]<namespace>/<host>/<kind>/<name>
//
// "chaos-lab/provider/kind-compose" is the short form, completed with the
// host's default registry and namespace. A registry is recognized by a dot or
// a colon in the first segment ("ghcr.io", "localhost:5000"), as Docker does.
package address

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// DefaultRegistry is the registry an address without one is read from.
const DefaultRegistry = "ghcr.io"

// ErrInvalid reports a string that is not a well-formed address.
var ErrInvalid = errors.New("invalid plugin address")

var segment = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Address names one plugin, at no particular version.
type Address struct {
	Registry  string
	Namespace string
	Host      string
	Kind      string
	Name      string
}

// Defaults complete a short address.
type Defaults struct {
	Registry  string // DefaultRegistry when empty
	Namespace string // required for a three-segment address
}

// Parse reads s, filling what it omits from d.
func Parse(s string, d Defaults) (Address, error) {
	parts := strings.Split(s, "/")
	var a Address
	switch {
	case len(parts) == 5 && isRegistry(parts[0]):
		a = Address{Registry: parts[0], Namespace: parts[1], Host: parts[2], Kind: parts[3], Name: parts[4]}
	case len(parts) == 4 && !isRegistry(parts[0]):
		a = Address{Namespace: parts[0], Host: parts[1], Kind: parts[2], Name: parts[3]}
	case len(parts) == 3:
		a = Address{Host: parts[0], Kind: parts[1], Name: parts[2]}
	default:
		return Address{}, fmt.Errorf(
			"%w %q: want [<registry>/]<namespace>/<host>/<kind>/<name> or <host>/<kind>/<name>",
			ErrInvalid,
			s,
		)
	}
	if a.Registry == "" {
		a.Registry = d.Registry
		if a.Registry == "" {
			a.Registry = DefaultRegistry
		}
	}
	if a.Namespace == "" {
		if d.Namespace == "" {
			return Address{}, fmt.Errorf("%w %q: no namespace, and no default namespace", ErrInvalid, s)
		}
		a.Namespace = d.Namespace
	}
	for _, p := range []struct{ field, v string }{
		{"namespace", a.Namespace}, {"host", a.Host}, {"kind", a.Kind}, {"name", a.Name},
	} {
		if !segment.MatchString(p.v) {
			return Address{}, fmt.Errorf(
				"%w %q: %s %q must be lowercase letters, digits and single hyphens",
				ErrInvalid,
				s,
				p.field,
				p.v,
			)
		}
	}
	return a, nil
}

func isRegistry(s string) bool { return strings.ContainsAny(s, ".:") || s == "localhost" }

// Repository is the OCI repository path within the registry.
func (a Address) Repository() string {
	return a.Namespace + "/" + a.Host + "/" + a.Kind + "/" + a.Name
}

// String is the full address, registry included. It is the key a lock file uses.
func (a Address) String() string { return a.Registry + "/" + a.Repository() }
