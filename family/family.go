// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package family describes plugin protocol families: a contract a plugin
// serves and a host speaks, such as a cluster provider or a stack engine.
//
// The registry knows no families of its own. Each host registers the ones it
// speaks, with the versions it accepts; each plugin declares the one it
// serves, and the version, in its artifact's config. A plugin is resolved and
// launched only when the two agree, and a mismatch is a *MismatchError that
// names both sides.
package family

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/blairham/plugin-registry/address"
)

// ErrMismatch reports a plugin whose family or protocol the host does not speak.
var ErrMismatch = errors.New("plugin protocol mismatch")

var name = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Cookie is the go-plugin handshake's magic cookie: the environment variable
// a host sets when it launches a plugin of the family, and its value. A
// plugin refuses to serve without it, and no plugin of another family can be
// started as this one.
type Cookie struct {
	Key   string
	Value string
}

// Family is one protocol family, as a host speaks it.
type Family struct {
	// Cookie is the family's go-plugin handshake cookie.
	Cookie Cookie
	// Name names the family: "cluster-provider".
	Name string
	// Type is the address type its plugins are published under:
	// "cluster/provider" (cluster/provider/k3s).
	Type string
	// Protocols are the protocol versions the host speaks, oldest first.
	Protocols []int
}

// Validate reports a family a host cannot register.
func (f Family) Validate() error {
	if !name.MatchString(f.Name) {
		return fmt.Errorf("family %q: a name is lowercase letters, digits and single hyphens", f.Name)
	}
	if _, err := address.Parse("x.y/z/"+f.Type+"/n", address.Defaults{}); err != nil {
		return fmt.Errorf("family %s: type %q: %w", f.Name, f.Type, err)
	}
	if len(f.Protocols) == 0 {
		return fmt.Errorf("family %s: no protocol versions", f.Name)
	}
	for i, p := range f.Protocols {
		if p < 1 || (i > 0 && p <= f.Protocols[i-1]) {
			return fmt.Errorf("family %s: protocols %v must be 1 or more, ascending, without repeats", f.Name, f.Protocols)
		}
	}
	if f.Cookie.Key == "" || f.Cookie.Value == "" {
		return fmt.Errorf("family %s: no handshake cookie", f.Name)
	}
	return nil
}

// Speaks reports whether the host speaks protocol version p of the family.
func (f Family) Speaks(p int) bool { return slices.Contains(f.Protocols, p) }

// Newest is the newest protocol version the host speaks.
func (f Family) Newest() int { return f.Protocols[len(f.Protocols)-1] }

// Set is the families one host registers.
type Set struct{ fams []Family }

// NewSet registers fams, refusing an invalid family and two that share a
// name, a type or a cookie.
func NewSet(fams ...Family) (*Set, error) {
	s := &Set{}
	for _, f := range fams {
		if err := s.Register(f); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Register adds f.
func (s *Set) Register(f Family) error {
	if err := f.Validate(); err != nil {
		return err
	}
	for _, g := range s.fams {
		switch {
		case g.Name == f.Name:
			return fmt.Errorf("family %s is registered twice", f.Name)
		case g.Type == f.Type:
			return fmt.Errorf("families %s and %s share the address type %s", g.Name, f.Name, f.Type)
		case g.Cookie == f.Cookie:
			return fmt.Errorf("families %s and %s share a handshake cookie", g.Name, f.Name)
		}
	}
	s.fams = append(s.fams, f)
	return nil
}

// All returns the registered families, in the order they were registered.
func (s *Set) All() []Family {
	if s == nil {
		return nil
	}
	return slices.Clone(s.fams)
}

// Named returns the family called n.
func (s *Set) Named(n string) (Family, bool) {
	if s != nil {
		for _, f := range s.fams {
			if f.Name == n {
				return f, true
			}
		}
	}
	return Family{}, false
}

// ForType returns the family whose plugins are published under type t.
func (s *Set) ForType(t string) (Family, bool) {
	if s != nil {
		for _, f := range s.fams {
			if f.Type == t {
				return f, true
			}
		}
	}
	return Family{}, false
}

// Types are the registered families' address types, for address.Defaults.
func (s *Set) Types() []string {
	all := s.All()
	out := make([]string, 0, len(all))
	for _, f := range all {
		out = append(out, f.Type)
	}
	return out
}

// Names are the registered families' names.
func (s *Set) Names() []string {
	all := s.All()
	out := make([]string, 0, len(all))
	for _, f := range all {
		out = append(out, f.Name)
	}
	return out
}

// Check is nil when the host speaks protocol p of the family called fam,
// for the plugin at plugin; otherwise a *MismatchError naming both sides.
func (s *Set) Check(host, plugin, fam string, p int) error {
	f, ok := s.Named(fam)
	if !ok {
		return &MismatchError{Host: host, Plugin: plugin, Family: fam, Protocol: p, HostFamilies: s.Names()}
	}
	if !f.Speaks(p) {
		return &MismatchError{Host: host, Plugin: plugin, Family: fam, Protocol: p, HostProtocols: f.Protocols}
	}
	return nil
}

// MismatchError is a plugin a host cannot speak to: the family it serves is
// not one the host registered, or the host does not speak its protocol
// version of it.
type MismatchError struct {
	// Host is the host's name: "chaos-lab".
	Host string
	// Plugin is the plugin's address, or its path when it was launched from one.
	Plugin string
	// Family is the family the plugin serves.
	Family string
	// HostFamilies are the families the host speaks, when it does not speak
	// Family at all.
	HostFamilies []string
	// HostProtocols are the versions of Family the host speaks, when it
	// speaks the family but not Protocol.
	HostProtocols []int
	// Protocol is the version the plugin speaks.
	Protocol int
}

func (e *MismatchError) Error() string {
	plugin := fmt.Sprintf("%s serves %s protocol %d", e.Plugin, e.Family, e.Protocol)
	if e.HostProtocols != nil {
		return fmt.Sprintf("%s; %s speaks %s protocol %s", plugin, e.Host, e.Family, versions(e.HostProtocols))
	}
	speaks := "no plugin families"
	if len(e.HostFamilies) > 0 {
		speaks = strings.Join(e.HostFamilies, ", ")
	}
	return fmt.Sprintf("%s; %s does not speak %s (it speaks %s)", plugin, e.Host, e.Family, speaks)
}

// Unwrap makes errors.Is(err, ErrMismatch) hold.
func (e *MismatchError) Unwrap() error { return ErrMismatch }

func versions(ps []int) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = strconv.Itoa(p)
	}
	if len(s) == 1 {
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}
