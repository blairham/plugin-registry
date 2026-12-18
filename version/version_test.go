// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package version_test

import (
	"errors"
	"testing"

	"github.com/blairham/plugin-registry/version"
)

func TestParse(t *testing.T) {
	for _, ok := range []string{"0.0.0", "1.2.3", "1.2.3-rc.1"} {
		if _, err := version.Parse(ok); err != nil {
			t.Errorf("Parse(%q) = %v; want ok", ok, err)
		}
	}
	for _, bad := range []string{"v1.2.3", "1.2", "1", "1.2.3+build", "latest", "", "01.2.3"} {
		if _, err := version.Parse(bad); !errors.Is(err, version.ErrInvalid) {
			t.Errorf("Parse(%q) = %v; want ErrInvalid", bad, err)
		}
	}
}

func TestParseConstraint(t *testing.T) {
	for _, ok := range []string{"latest", "1.2.3", "^1.2", "~1.2.3", ">=1.0 <2"} {
		if _, err := version.ParseConstraint(ok); err != nil {
			t.Errorf("ParseConstraint(%q) = %v; want ok", ok, err)
		}
	}
	for _, bad := range []string{"", "^v1.2", "1.2.3+x", "not a range"} {
		if _, err := version.ParseConstraint(bad); !errors.Is(err, version.ErrInvalid) {
			t.Errorf("ParseConstraint(%q) = %v; want ErrInvalid", bad, err)
		}
	}
}

// Registry tags as they really appear: versions mixed with signature tags.
var tags = []string{
	"0.6.0", "0.6.1", "0.7.0", "0.7.1-rc.1", "1.0.0",
	"sha256-2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824.sig",
	"v0.9.0", // the wrong spelling is skipped, never chosen
}

func TestSelect(t *testing.T) {
	tests := []struct{ constraint, want string }{
		{"latest", "1.0.0"},
		{"^0.6", "0.6.1"},
		{"~0.6.0", "0.6.1"},
		{"0.6.0", "0.6.0"},
		{">=0.7.0-0 <0.8", "0.7.1-rc.1"}, // a range that names a pre-release may pick one
		{"^0.7", "0.7.0"},                // one that does not, never does
	}
	for _, tt := range tests {
		t.Run(tt.constraint, func(t *testing.T) {
			c, err := version.ParseConstraint(tt.constraint)
			if err != nil {
				t.Fatal(err)
			}
			v, err := version.Select(tags, c, nil)
			if err != nil || v.String() != tt.want {
				t.Fatalf("Select(%q) = %s, %v; want %s", tt.constraint, v, err, tt.want)
			}
		})
	}
}

func TestSelectSkipsUnusableVersions(t *testing.T) {
	c, _ := version.ParseConstraint("^0.6")
	// 0.6.1 is missing a platform: the next one down is chosen, never a partial one.
	v, err := version.Select(tags, c, func(v version.Version) bool { return v.String() != "0.6.1" })
	if err != nil || v.String() != "0.6.0" {
		t.Fatalf("Select = %s, %v; want 0.6.0", v, err)
	}
	_, err = version.Select(tags, c, func(version.Version) bool { return false })
	if !errors.Is(err, version.ErrNoMatch) {
		t.Fatalf("err = %v; want ErrNoMatch", err)
	}
}

func TestSelectNoMatch(t *testing.T) {
	c, _ := version.ParseConstraint("^2.0")
	if _, err := version.Select(tags, c, nil); !errors.Is(err, version.ErrNoMatch) {
		t.Fatalf("err = %v; want ErrNoMatch", err)
	}
}
