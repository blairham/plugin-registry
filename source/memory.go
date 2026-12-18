// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package source

import (
	"context"
	"slices"
	"sync"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content/memory"
)

// Memory returns an empty in-memory target: scratch space, such as for
// working out what a publish would produce without pushing it.
func Memory() (Target, error) { return &memTarget{Store: memory.New()}, nil }

type memTarget struct {
	*memory.Store
	tags []string
	mu   sync.Mutex
}

func (m *memTarget) Tag(ctx context.Context, d ocispec.Descriptor, ref string) error {
	if err := m.Store.Tag(ctx, d, ref); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Contains(m.tags, ref) {
		m.tags = append(m.tags, ref)
		slices.Sort(m.tags)
	}
	return nil
}

func (m *memTarget) Tags(_ context.Context, last string, fn func([]string) error) error {
	m.mu.Lock()
	tags := slices.Clone(m.tags)
	m.mu.Unlock()
	i, _ := slices.BinarySearch(tags, last)
	if last != "" && i < len(tags) && tags[i] == last {
		i++
	}
	return fn(tags[i:])
}
