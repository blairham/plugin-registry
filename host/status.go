// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"maps"
	"os"
	"slices"

	"github.com/blairham/plugin-registry/digest"
)

// Status is one plugin as `list` shows it.
type Status struct {
	Address    string // full address
	Constraint string // what the config requires; empty if only locked or overridden
	Locked     string // the pinned version; empty if not locked
	Override   string // the dev override's path, if any
	Cached     bool   // this platform's binary is in the cache
	Stale      bool   // locked, but nothing requires it any more
}

// Status lists every plugin the config requires, the lock pins or a dev
// override names, sorted by address.
func (h *Host) Status() ([]Status, error) {
	l, err := h.Lock()
	if err != nil {
		return nil, err
	}
	c, err := h.cache()
	if err != nil {
		return nil, err
	}
	byAddr := map[string]*Status{}
	get := func(a string) *Status {
		if s, ok := byAddr[a]; ok {
			return s
		}
		s := &Status{Address: a}
		byAddr[a] = s
		return s
	}
	for k, v := range h.Requires {
		a, perr := h.Parse(k)
		if perr != nil {
			return nil, perr
		}
		get(a.String()).Constraint = v
	}
	for k, v := range h.DevOverrides {
		a, perr := h.Parse(k)
		if perr != nil {
			return nil, perr
		}
		get(a.String()).Override = v
	}
	for k, e := range l.Plugins {
		s := get(k)
		s.Locked = e.Version
		s.Stale = s.Constraint == ""
		if m, ok := e.Platforms[Platform().String()]; ok {
			_, serr := os.Stat(c.Path(digest.Digest(m)))
			s.Cached = serr == nil
		}
	}
	out := make([]Status, 0, len(byAddr))
	for _, k := range slices.Sorted(maps.Keys(byAddr)) {
		out = append(out, *byAddr[k])
	}
	return out, nil
}
