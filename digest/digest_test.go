// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package digest_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/digest"
)

func TestParse(t *testing.T) {
	good := "sha256:" + strings.Repeat("ab", 32)
	tests := []struct {
		name, in string
		ok       bool
	}{
		{name: "valid", in: good, ok: true},
		{name: "other algorithm", in: "sha512:" + strings.Repeat("ab", 32)},
		{name: "no algorithm", in: strings.Repeat("ab", 32)},
		{name: "short", in: "sha256:abcd"},
		{name: "uppercase", in: "sha256:" + strings.Repeat("AB", 32)},
		{name: "not hex", in: "sha256:" + strings.Repeat("zz", 32)},
		{name: "empty", in: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := digest.Parse(tt.in)
			if tt.ok {
				if err != nil || d.String() != tt.in {
					t.Fatalf("Parse(%q) = %q, %v; want it back", tt.in, d, err)
				}
				return
			}
			if !errors.Is(err, digest.ErrInvalid) {
				t.Fatalf("Parse(%q) error = %v; want ErrInvalid", tt.in, err)
			}
		})
	}
}

func TestFromBytesAndReaderAgree(t *testing.T) {
	// The sha256 of "hello", so the instrument is checked against a known answer.
	const want = "sha256:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := digest.FromBytes([]byte("hello")); got != want {
		t.Fatalf("FromBytes = %s, want %s", got, want)
	}
	got, err := digest.FromReader(strings.NewReader("hello"))
	if err != nil || got != want {
		t.Fatalf("FromReader = %s, %v; want %s", got, err, want)
	}
	if h := digest.Digest(want).Hex(); len(h) != 64 {
		t.Fatalf("Hex() = %q", h)
	}
}
