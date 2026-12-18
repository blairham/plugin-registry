// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package cache stores plugin content by digest, shared by every host on the
// machine. An entry is written under a temporary name, checked against its
// digest and only then renamed into place, so a half-written entry is never
// visible. Every read checks the digest again, so a cached binary that changed
// on disk is refused before it is run.
package cache

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/blairham/plugin-registry/digest"
)

// ErrNotFound reports a digest the cache does not hold.
var ErrNotFound = errors.New("not in cache")

// Cache is a directory of content keyed by digest.
type Cache struct{ Dir string }

// DefaultDir is $XDG_CACHE_HOME/blairham/plugins when XDG_CACHE_HOME is set,
// else the platform's user cache directory (~/.cache on Linux,
// ~/Library/Caches on macOS) with blairham/plugins under it.
func DefaultDir() (string, error) {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		var err error
		if base, err = os.UserCacheDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "blairham", "plugins"), nil
}

// Path is where d's content lives, whether or not it is there yet.
func (c Cache) Path(d digest.Digest) string {
	return filepath.Join(c.Dir, digest.Algorithm, d.Hex())
}

// Put stores everything r yields under want, and returns its path. Content
// whose digest is not want is discarded and reported as a *digest.MismatchError.
// Putting a digest the cache already holds verifies the existing entry and
// returns it.
func (c Cache) Put(want digest.Digest, r io.Reader) (string, error) {
	if _, err := digest.Parse(string(want)); err != nil {
		return "", err
	}
	if p, err := c.Get(want); err == nil {
		return p, nil
	}
	dst := c.Path(want)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp) //nolint:errcheck // gone after a successful rename

	v := digest.NewVerifier()
	if _, err := io.Copy(io.MultiWriter(f, v), r); err != nil {
		f.Close() //nolint:errcheck,gosec // the copy error is the one to report
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if got := v.Digest(); got != want {
		return "", &digest.MismatchError{Want: want, Got: got}
	}
	if err := os.Chmod(tmp, 0o555); err != nil { //nolint:gosec // a cached plugin is executed
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Get returns d's path after checking that its content still has digest d.
func (c Cache) Get(d digest.Digest) (string, error) {
	p := c.Path(d)
	f, err := os.Open(p) //nolint:gosec // a path under the cache, from a validated digest
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", ErrNotFound, d)
	}
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only
	got, err := digest.FromReader(f)
	if err != nil {
		return "", err
	}
	if got != d {
		return "", fmt.Errorf("cached %s: %w", p, &digest.MismatchError{Want: d, Got: got})
	}
	return p, nil
}

// Prune removes every entry whose digest keep does not report, and returns
// the digests it removed, sorted.
func (c Cache) Prune(keep func(digest.Digest) bool) ([]digest.Digest, error) {
	dir := filepath.Join(c.Dir, digest.Algorithm)
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []digest.Digest
	for _, e := range ents {
		d, err := digest.Parse(digest.Algorithm + ":" + e.Name())
		if err != nil {
			continue // a temporary file, or something that is not ours
		}
		if keep(d) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed = append(removed, d)
	}
	slices.Sort(removed)
	return removed, nil
}
