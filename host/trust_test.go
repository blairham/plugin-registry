// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package host_test

import (
	"regexp"
	"testing"

	"github.com/blairham/plugin-registry/host"
)

// TestDefaultTrust: a plugin is trusted only from publish-plugin.yml, at any
// tag; a fragment also from publish-fragment.yml. Which tag a
// version needs is signature.SignedFrom's to check.
func TestDefaultTrust(t *testing.T) {
	tr := host.DefaultTrust("acme")
	plugin := regexp.MustCompile(tr.Identity)
	fragment := regexp.MustCompile(tr.FragmentIdentity)
	const repo = "https://github.com/acme/fragments/.github/workflows/"
	for _, tt := range []struct {
		san              string
		plugin, fragment bool
	}{
		{repo + "publish-plugin.yml@refs/tags/v0.2.0", true, true},
		{repo + "publish-fragment.yml@refs/tags/kafka/v3.7.1", false, true},
		{repo + "publish-plugin.yml@refs/tags/kafka/v3.7.1", true, true},
		{repo + "publish-plugin.yml@refs/tags/plugins/kafka/v3.7.1", true, true},
		{repo + "publish-fragment.yml@refs/heads/main", false, false},
		{repo + "release.yml@refs/tags/v0.2.0", false, false},
		{"https://github.com/evil/fragments/.github/workflows/publish-fragment.yml@refs/tags/v0.2.0", false, false},
	} {
		if got := plugin.MatchString(tt.san); got != tt.plugin {
			t.Errorf("plugin identity matches %s: %v, want %v", tt.san, got, tt.plugin)
		}
		if got := fragment.MatchString(tt.san); got != tt.fragment {
			t.Errorf("fragment identity matches %s: %v, want %v", tt.san, got, tt.fragment)
		}
	}
}
