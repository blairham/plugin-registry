// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package address parses plugin addresses:
//
//	[<registry>/]<namespace>/<type>/<name>
//
// The type is two or more segments and says what the plugin is, not which
// program runs it: "cluster/provider" (cluster/provider/k3s), "stack/engine",
// "cloud/aws/service" (cloud/aws/service/s3). An older address names its host
// in the type's first segment instead ("chaos-lab/provider/kind-compose"); it
// parses exactly as it always did.
//
// A short address leaves out the registry and namespace, which the host's
// defaults complete. A registry is recognized by a dot or a colon in the
// first segment ("ghcr.io", "localhost:5000"), as Docker does, and any OCI
// registry will do.
//
// Without a registry, a four-segment address is ambiguous: a namespace and a
// two-segment type, or a short address with a three-segment type. Parse
// settles it with the types the host speaks (Defaults.Types), and otherwise
// reads it as namespace-qualified, as it always has.
package address

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// DefaultRegistry is the registry an address without one is read from.
const DefaultRegistry = "ghcr.io"

// MinTypeSegments is the fewest segments a type has.
const MinTypeSegments = 2

// ErrInvalid reports a string that is not a well-formed address.
var ErrInvalid = errors.New("invalid plugin address")

var segment = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Address names one plugin, at no particular version.
//
// Its type is Host and Kind together (Type): Kind is the type's last segment
// and Host is the rest. For an older address Host is the program that hosts
// the plugin ("chaos-lab"); for a host-neutral one it is the type's domain
// ("cluster", "cloud/aws").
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
	Namespace string // required for a short address
	// Types are the address types the host speaks ("cluster/provider"),
	// which tell a short address from a namespace-qualified one.
	Types []string
}

// Parse reads s, filling what it omits from d.
func Parse(s string, d Defaults) (Address, error) {
	parts := strings.Split(s, "/")
	reg, ns, typ, name, err := split(s, parts, d.Types)
	if err != nil {
		return Address{}, err
	}
	if reg == "" {
		reg = d.Registry
		if reg == "" {
			reg = DefaultRegistry
		}
	}
	if ns == "" {
		if d.Namespace == "" {
			return Address{}, fmt.Errorf("%w %q: no namespace, and no default namespace", ErrInvalid, s)
		}
		ns = d.Namespace
	}
	checks := []struct{ field, v string }{{"namespace", ns}}
	for _, t := range typ {
		checks = append(checks, struct{ field, v string }{"type", t})
	}
	checks = append(checks, struct{ field, v string }{"name", name})
	for _, p := range checks {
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
	return Address{
		Registry:  reg,
		Namespace: ns,
		Host:      strings.Join(typ[:len(typ)-1], "/"),
		Kind:      typ[len(typ)-1],
		Name:      name,
	}, nil
}

// ParseQualified reads an address that always names its namespace,
// [<registry>/]<namespace>/<type>/<name>, as a publisher writes it: no host's
// types are needed to read a type of any depth.
func ParseQualified(s string) (Address, error) {
	if first, _, _ := strings.Cut(s, "/"); !isRegistry(first) {
		s = DefaultRegistry + "/" + s
	}
	return Parse(s, Defaults{})
}

// split takes s apart into registry (or ""), namespace (or ""), type and name.
func split(s string, parts, types []string) (reg, ns string, typ []string, name string, err error) {
	n := len(parts)
	name = parts[n-1]
	switch {
	case isRegistry(parts[0]):
		// A registry is always followed by a namespace.
		if n >= 3+MinTypeSegments {
			return parts[0], parts[1], parts[2 : n-1], name, nil
		}
	case n < 1+MinTypeSegments:
	case n > 3 && known(types, parts[:n-1]) && known(types, parts[1:n-1]):
		return "", "", nil, "", fmt.Errorf("%w %q: reads as type %s or as namespace %s and type %s",
			ErrInvalid, s, strings.Join(parts[:n-1], "/"), parts[0], strings.Join(parts[1:n-1], "/"))
	case known(types, parts[:n-1]):
		return "", "", parts[:n-1], name, nil
	case n > 1+MinTypeSegments && known(types, parts[1:n-1]):
		return "", parts[0], parts[1 : n-1], name, nil
	case n == 1+MinTypeSegments:
		return "", "", parts[:n-1], name, nil
	case n == 2+MinTypeSegments:
		return "", parts[0], parts[1 : n-1], name, nil
	}
	return "", "", nil, "", fmt.Errorf(
		"%w %q: want [<registry>/]<namespace>/<type>/<name> or <type>/<name>, with a type of two or more segments%s",
		ErrInvalid, s, typesHint(types),
	)
}

func known(types, typ []string) bool {
	return len(typ) >= MinTypeSegments && slices.Contains(types, strings.Join(typ, "/"))
}

func typesHint(types []string) string {
	if len(types) == 0 {
		return ""
	}
	return " (this host speaks " + strings.Join(types, ", ") + ")"
}

func isRegistry(s string) bool { return strings.ContainsAny(s, ".:") || s == "localhost" }

// Type is the address's type: "cluster/provider", "chaos-lab/provider".
func (a Address) Type() string {
	if a.Host == "" {
		return a.Kind
	}
	return a.Host + "/" + a.Kind
}

// Repository is the OCI repository path within the registry.
func (a Address) Repository() string {
	return a.Namespace + "/" + a.Type() + "/" + a.Name
}

// String is the full address, registry included. It is the key a lock file uses.
func (a Address) String() string { return a.Registry + "/" + a.Repository() }

// Short is the address without its registry and namespace: the key the index
// and the catalog use.
func (a Address) Short() string { return a.Type() + "/" + a.Name }
