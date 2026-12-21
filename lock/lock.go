// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package lock reads and writes a host's lock file: the digest every plugin
// a project uses is pinned to, for every platform the project supports.
//
// Each host owns its own lock (chaos-lab.lock, kind-compose.lock); the format
// is shared. A write replaces the file atomically, under an exclusive file lock
// beside it, so parallel runs never interleave. In frozen mode a lock that does
// not already pin what is required is an error, never a write.
package lock

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"go.yaml.in/yaml/v3"

	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/version"
)

// FormatVersion is the lock format this package reads and writes.
const FormatVersion = 1

// ErrFrozen reports a lock that lacks an entry frozen mode needs.
var ErrFrozen = errors.New("lock is frozen")

// ErrInvalid reports a lock file that does not parse or does not validate.
var ErrInvalid = errors.New("invalid lock file")

// Lock is the whole file.
type Lock struct {
	Plugins map[string]Entry `yaml:"plugins"`
	// Fragments pins every fragment the project uses, directly or through
	// another fragment. Absent from a lock that pins none, so adding fragments
	// to this format changed no existing lock.
	Fragments map[string]FragmentEntry `yaml:"fragments,omitempty"`
	Platforms []string                 `yaml:"platforms"`
	Version   int                      `yaml:"version"`
}

// ProjectRequirer is the requirer a project's own fragment requirements are
// recorded under in FragmentEntry.RequiredBy: "project#<instance>".
const ProjectRequirer = "project"

// FragmentEntry pins one fragment. A fragment is one manifest for every
// platform, so it has a single digest.
type FragmentEntry struct {
	// RequiredBy maps each requirement, "<requirer>#<name>", to its
	// constraint. The requirer is ProjectRequirer or the requiring fragment's
	// address. Every constraint allows Version: that is the one-version rule.
	RequiredBy map[string]string `yaml:"requiredBy"`
	Version    string            `yaml:"version"`
	Digest     digest.Digest     `yaml:"digest"` // the manifest
	Signer     Signer            `yaml:"signer"`
}

// Entry pins one plugin.
type Entry struct {
	Version    string            `yaml:"version"`
	Constraint string            `yaml:"constraint"`
	Digest     digest.Digest     `yaml:"digest"`    // the image index
	Platforms  map[string]string `yaml:"platforms"` // os/arch -> that platform's manifest digest
	Signer     Signer            `yaml:"signer"`
}

// Signer is the identity the entry's signature was verified against.
type Signer struct {
	Issuer   string `yaml:"issuer"`
	Identity string `yaml:"identity"`
}

// SameAs reports whether s is the signer o was, across versions: the same
// issuer and the same workflow (the identity without its @<ref>), from the same
// kind of ref. The ref itself is each version's own tag by design, so a new
// version always has a new one; what matters is a different repository or
// workflow, or a move between kinds of tag (v<version> to <name>/v<version>).
func (s Signer) SameAs(o Signer) bool {
	id, ref := splitRef(s.Identity)
	oid, oref := splitRef(o.Identity)
	return s.Issuer == o.Issuer && id == oid && refKind(ref) == refKind(oref)
}

// splitRef splits a workflow identity at its last @: the workflow, and the
// ref it ran from. An identity with no @ is all workflow.
func splitRef(identity string) (workflow, ref string) {
	if i := strings.LastIndex(identity, "@"); i >= 0 {
		return identity[:i], identity[i+1:]
	}
	return identity, ""
}

// refKind is a ref without the version it ends in: refs/tags/v1.2.3 is
// refs/tags/, refs/tags/kind-fragments/v1.2.3 is refs/tags/kind-fragments/. A
// ref that ends in no version is its own kind.
func refKind(ref string) string {
	i := strings.LastIndex(ref, "/")
	last := ref[i+1:]
	if len(last) > 1 && last[0] == 'v' && last[1] >= '0' && last[1] <= '9' {
		return ref[:i+1]
	}
	return ref
}

// New returns an empty lock for the given platforms.
func New(platforms ...string) *Lock {
	l := &Lock{Version: FormatVersion, Plugins: map[string]Entry{}}
	for _, p := range platforms {
		l.AddPlatform(p)
	}
	return l
}

// AddPlatform records that the lock must cover p. Entries resolved before it
// was added lack it until they are resolved again.
func (l *Lock) AddPlatform(p string) {
	if !slices.Contains(l.Platforms, p) {
		l.Platforms = append(l.Platforms, p)
		slices.Sort(l.Platforms)
	}
}

// Read loads the lock at path. A missing file is an empty lock and ok=false.
func Read(path string) (l *Lock, ok bool, err error) {
	b, err := os.ReadFile(path) //nolint:gosec // the host names its own project's lock file
	if errors.Is(err, fs.ErrNotExist) {
		return New(), false, nil
	}
	if err != nil {
		return nil, false, err
	}
	l, err = Parse(b)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", path, err)
	}
	return l, true, nil
}

// Parse decodes and validates a lock. Unknown keys are an error: a lock written
// by a newer format must not be half-read by an older host.
func Parse(b []byte) (*Lock, error) {
	var l Lock
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if l.Plugins == nil {
		l.Plugins = map[string]Entry{}
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return &l, nil
}

// Validate checks every field a resolver will trust.
func (l *Lock) Validate() error {
	if l.Version != FormatVersion {
		return fmt.Errorf("%w: format version %d, this build reads %d", ErrInvalid, l.Version, FormatVersion)
	}
	for addr, e := range l.Plugins {
		if _, err := version.Parse(e.Version); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalid, addr, err)
		}
		if _, err := version.ParseConstraint(e.Constraint); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalid, addr, err)
		}
		if _, err := digest.Parse(string(e.Digest)); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrInvalid, addr, err)
		}
		for p, d := range e.Platforms {
			if _, err := digest.Parse(d); err != nil {
				return fmt.Errorf("%w: %s %s: %w", ErrInvalid, addr, p, err)
			}
		}
	}
	for addr, e := range l.Fragments {
		if err := e.validate(); err != nil {
			return fmt.Errorf("%w: fragment %s: %w", ErrInvalid, addr, err)
		}
	}
	return nil
}

func (e FragmentEntry) validate() error {
	v, err := version.Parse(e.Version)
	if err != nil {
		return err
	}
	if _, err := digest.Parse(string(e.Digest)); err != nil {
		return err
	}
	if len(e.RequiredBy) == 0 {
		return errors.New("required by nothing")
	}
	for by, s := range e.RequiredBy {
		requirer, name, ok := strings.Cut(by, "#")
		if !ok || requirer == "" || name == "" {
			return fmt.Errorf("requiredBy %q: want <requirer>#<name>", by)
		}
		c, err := version.ParseConstraint(s)
		if err != nil {
			return fmt.Errorf("requiredBy %s: %w", by, err)
		}
		if !c.Allows(v) {
			return fmt.Errorf("requiredBy %s: %s does not allow %s", by, s, e.Version)
		}
	}
	return nil
}

// Missing lists, sorted, what the lock does not yet pin: each required address
// with no entry, and each entry lacking a platform the lock covers.
func (l *Lock) Missing(required []string) []string {
	var out []string
	for _, a := range required {
		e, ok := l.Plugins[a]
		if !ok {
			out = append(out, a)
			continue
		}
		for _, p := range l.Platforms {
			if _, ok := e.Platforms[p]; !ok {
				out = append(out, a+" ("+p+")")
			}
		}
	}
	slices.Sort(out)
	return out
}

// CheckFrozen returns an ErrFrozen error naming everything Missing reports.
func (l *Lock) CheckFrozen(required []string) error {
	if m := l.Missing(required); len(m) > 0 {
		return fmt.Errorf(
			"%w: not pinned: %s (run init without --locked, and commit the lock)",
			ErrFrozen,
			strings.Join(m, ", "),
		)
	}
	return nil
}

// Marshal encodes the lock. Map keys are sorted, so the same lock always
// encodes to the same bytes and a diff shows only what moved.
func (l *Lock) Marshal() ([]byte, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(l); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Write replaces the lock at path atomically: a temporary file in the same
// directory, renamed over it. Callers that read, change and write hold Update's
// file lock around all three.
func (l *Lock) Write(path string) error {
	b, err := l.Marshal()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) //nolint:errcheck // gone after a successful rename
	if _, err := f.Write(b); err != nil {
		f.Close() //nolint:errcheck,gosec // the write error is the one to report
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close() //nolint:errcheck,gosec // the sync error is the one to report
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil { //nolint:gosec // a lock file is committed and read by everyone
		return err
	}
	return os.Rename(tmp, path)
}

// Update reads the lock at path, lets fn change it, and writes it back if fn
// returns nil, all under an exclusive lock on path+".lock". It waits for the
// file lock until ctx is done.
func Update(ctx context.Context, path string, fn func(*Lock) error) error {
	fl := flock.New(path + ".lock")
	ok, err := fl.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return fmt.Errorf("locking %s: %w", path, err)
	}
	if !ok {
		return fmt.Errorf("locking %s: %w", path, ctx.Err())
	}
	defer fl.Unlock() //nolint:errcheck // released on exit either way

	l, _, err := Read(path)
	if err != nil {
		return err
	}
	if err := fn(l); err != nil {
		return err
	}
	return l.Write(path)
}
