// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/digest"
	"github.com/blairham/plugin-registry/lock"
)

// The plugin directory is shared by every host and every project on the
// machine, so pruning needs to know every lock that might reference it. Each
// host records its lock file's path beside the cache whenever it resolves;
// prune reads them all, whichever host wrote them, drops the ones that no
// longer exist, and keeps every blob a surviving lock pins. What a host's
// own records still run (InUse) it writes beside them too, under its name,
// each time it prunes and on RecordInUse, so a prune run by another host
// keeps it.

func (h *Host) cache() (cache.Cache, error) {
	if h.Cache.Dir != "" {
		return h.Cache, nil
	}
	dir, err := cache.SharedDir()
	if err != nil {
		return cache.Cache{}, err
	}
	legacy, err := cache.DefaultDir(h.Name)
	if err != nil {
		return cache.Cache{}, err
	}
	return cache.Cache{Dir: dir, Legacy: []string{legacy}}, nil
}

func knownLocksPath(c cache.Cache) string {
	return filepath.Join(c.Dir, "plugin-locks.txt")
}

// recordLock adds the project's lock to the machine's list of known locks.
func (h *Host) recordLock(ctx context.Context) error {
	c, err := h.cache()
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(h.LockPath)
	if err != nil {
		return err
	}
	return editKnownLocks(ctx, c, func(paths []string) []string {
		if slices.Contains(paths, abs) {
			return paths
		}
		return append(paths, abs)
	})
}

func editKnownLocks(ctx context.Context, c cache.Cache, fn func([]string) []string) error {
	p := knownLocksPath(c)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	fl := flock.New(p + ".lock")
	ok, err := fl.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil || !ok {
		return errors.Join(errors.New("locking the known-locks list"), err)
	}
	defer fl.Unlock() //nolint:errcheck // released on exit regardless
	paths, err := readKnownLocks(p)
	if err != nil {
		return err
	}
	before := slices.Clone(paths)
	paths = fn(paths)
	if slices.Equal(before, paths) {
		return nil
	}
	tmp := p + ".tmp"
	if werr := os.WriteFile(tmp, []byte(strings.Join(paths, "\n")+"\n"), 0o600); werr != nil {
		return werr
	}
	return os.Rename(tmp, p)
}

func readKnownLocks(p string) ([]string, error) {
	f, err := os.Open(p) //nolint:gosec // beside the user's own cache
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	var out []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		if line := strings.TrimSpace(s.Text()); line != "" {
			out = append(out, line)
		}
	}
	return out, s.Err()
}

// Prune removes cached blobs that no known lock on this machine pins, and
// forgets locks that no longer exist. It returns what it removed.
func (h *Host) Prune(ctx context.Context) ([]digest.Digest, error) {
	c, err := h.cache()
	if err != nil {
		return nil, err
	}
	keep := map[digest.Digest]bool{}
	var keepErr error
	err = editKnownLocks(ctx, c, func(paths []string) []string {
		alive := paths[:0:0]
		for _, p := range paths {
			l, ok, rerr := lock.Read(p)
			if rerr != nil {
				// An unreadable lock still counts: never prune what it might pin.
				keepErr = errors.Join(keepErr, rerr)
				alive = append(alive, p)
				continue
			}
			if !ok {
				continue
			}
			alive = append(alive, p)
			for _, e := range l.Plugins {
				for _, m := range e.Platforms {
					keepManifest(c, digest.Digest(m), keep)
				}
			}
			for _, e := range l.Fragments {
				keepManifest(c, e.Digest, keep)
			}
		}
		return alive
	})
	if err != nil {
		return nil, err
	}
	if keepErr != nil {
		return nil, errors.Join(errors.New("not pruning: a known lock could not be read"), keepErr)
	}
	if h.InUse != nil {
		if rerr := h.RecordInUse(); rerr != nil {
			return nil, fmt.Errorf("not pruning: %w", rerr)
		}
	}
	used, err := readInUse(c)
	if err != nil {
		return nil, fmt.Errorf("not pruning: %w", err)
	}
	for _, d := range used {
		keep[d] = true
	}
	return c.Prune(func(d digest.Digest) bool { return keep[d] })
}

// inUseDir holds each host's record of what it still runs, one file a host.
func inUseDir(c cache.Cache) string { return filepath.Join(c.Dir, "in-use") }

// RecordInUse writes what InUse lists beside the plugin directory, so that a
// prune by any host keeps it. A host whose records change (it set up an
// environment it will tear down with the same plugin) calls it then; Prune
// calls it too.
func (h *Host) RecordInUse() error {
	if h.InUse == nil {
		return nil
	}
	used, err := h.InUse()
	if err != nil {
		return fmt.Errorf("%s could not list the plugins it still uses: %w", h.Name, err)
	}
	c, err := h.cache()
	if err != nil {
		return err
	}
	if _, err = cache.DefaultDir(h.Name); err != nil {
		return err // the name must be a safe file name
	}
	lines := make([]string, 0, len(used))
	for _, d := range used {
		lines = append(lines, string(d))
	}
	slices.Sort(lines)
	dir := inUseDir(c)
	if merr := os.MkdirAll(dir, 0o700); merr != nil {
		return merr
	}
	p := filepath.Join(dir, h.Name)
	tmp := p + ".tmp"
	if werr := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); werr != nil {
		return werr
	}
	return os.Rename(tmp, p)
}

// readInUse is every host's record of what it still runs.
func readInUse(c cache.Cache) ([]digest.Digest, error) {
	entries, err := os.ReadDir(inUseDir(c))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []digest.Digest
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		lines, rerr := readKnownLocks(filepath.Join(inUseDir(c), e.Name()))
		if rerr != nil {
			return nil, rerr
		}
		for _, l := range lines {
			d, perr := digest.Parse(l)
			if perr != nil {
				return nil, fmt.Errorf("%s's record of the plugins it uses: %w", e.Name(), perr)
			}
			out = append(out, d)
		}
	}
	return out, nil
}

// keepManifest keeps a cached platform manifest and the blobs it names.
func keepManifest(c cache.Cache, m digest.Digest, keep map[digest.Digest]bool) {
	keep[m] = true
	p, err := c.Get(m)
	if err != nil {
		return // not cached: nothing of it to keep
	}
	b, err := os.ReadFile(p) //nolint:gosec // a verified cache entry
	if err != nil {
		return
	}
	var man ocispec.Manifest
	if json.Unmarshal(b, &man) != nil {
		return
	}
	keep[digest.Digest(man.Config.Digest)] = true
	for _, l := range man.Layers {
		keep[digest.Digest(l.Digest)] = true
	}
}
