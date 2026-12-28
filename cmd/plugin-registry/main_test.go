// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blairham/plugin-registry/cache"
	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/host"
	"github.com/blairham/plugin-registry/source"
)

func cmd(t *testing.T, code int, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if got := run(args, &out, &errOut); got != code {
		t.Fatalf("plugin-registry %v exited %d; want %d\nstdout: %s\nstderr: %s", args, got, code, &out, &errOut)
	}
	return out.String() + errOut.String()
}

// TestTheDeveloperFlow is the design's "testing the publish path without
// publishing": keygen, publish to a layout, build and push the index, then a
// host that trusts the key resolves through all of it.
func TestTheDeveloperFlow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CHAOS_LAB_DEV_OVERRIDES", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("CI", "") // CI makes a host frozen; this test resolves a fresh lock

	cmd(t, 0, "dev", "keygen")
	if out := cmd(t, 1, "dev", "keygen"); !strings.Contains(out, "exists") {
		t.Fatalf("second keygen: %s", out)
	}
	priv, pub, err := devconfig.KeyPaths()
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(priv); st.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode %v", st.Mode().Perm())
	}

	reg := source.LayoutScheme + t.TempDir()
	bin := filepath.Join(t.TempDir(), "kind-compose-provider")
	if err = os.WriteFile(bin, []byte("the plugin"), 0o600); err != nil {
		t.Fatal(err)
	}
	plat := host.Platform().String()
	publish := []string{
		"publish", "-to=" + reg, "-address=acme/chaos-lab/provider/kind-compose", "-version=v0.7.0",
		"-protocol=1", "-binary=" + plat + "=" + bin,
	}
	if out := cmd(t, 1, publish...); !strings.Contains(out, "id-token: write") {
		t.Fatalf("keyless publish outside Actions: %s", out)
	}
	if out := cmd(t, 0, append(publish, "-dev-key="+priv)...); !strings.Contains(out, "signed") {
		t.Fatalf("publish: %s", out)
	}
	// The same release again finishes rather than fails.
	cmd(t, 0, append(publish, "-dev-key="+priv)...)

	catalog := filepath.Join(t.TempDir(), "catalog.yaml")
	err = os.WriteFile(
		catalog,
		[]byte(
			"plugins:\n  chaos-lab/provider/kind-compose:\n    description: Run scenarios against kind-compose\n    source: https://github.com/acme/kind-compose-provider\n",
		),
		0o600,
	)
	if err != nil {
		t.Fatal(err)
	}
	build := []string{"index", "build", "-namespace=acme", "-catalog=" + catalog, "-registry=" + reg}
	if out := cmd(t, 0, build...); !strings.Contains(out, `"0.7.0"`) {
		t.Fatalf("index build (print): %s", out)
	}
	cmd(t, 0, append(build, "-push", "-dev-key="+priv)...)
	// Rebuilding reads and verifies the index just pushed.
	cmd(t, 0, append(build, "-push", "-dev-key="+priv)...)

	// A host trusting the key, mirrored to the layout, resolves through it all.
	var stderr bytes.Buffer
	h := &host.Host{
		Name: "chaos-lab", Version: "0.9.0", Namespace: "acme",
		Requires: map[string]string{"chaos-lab/provider/kind-compose": "^0.7"},
		Mirrors:  map[string]string{"ghcr.io/acme": reg},
		LockPath: filepath.Join(t.TempDir(), "chaos-lab.lock"),
		Cache:    cache.Cache{Dir: t.TempDir()},
		Stderr:   &stderr,
	}
	f, err := devconfig.Load(mustPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Trust("acme", pub); err != nil {
		t.Fatal(err)
	}
	if err = f.Save(mustPath(t)); err != nil {
		t.Fatal(err)
	}
	if err = h.LoadDev(); err != nil {
		t.Fatal(err)
	}
	p, err := h.Plugin(t.Context(), "chaos-lab/provider/kind-compose")
	if err != nil {
		t.Fatalf("host resolve: %v\n%s", err, &stderr)
	}
	if b, _ := os.ReadFile(p); string(b) != "the plugin" {
		t.Fatalf("binary = %q", b)
	}
	if strings.Contains(stderr.String(), "unavailable") {
		t.Fatalf("the host did not read the index: %s", &stderr)
	}
	d, err := h.Index(t.Context(), "acme")
	if err != nil || len(d.Search("kind-compose")) != 1 {
		t.Fatalf("index through the host: %v", err)
	}
}

func mustPath(t *testing.T) string {
	t.Helper()
	p, err := devconfig.Path("chaos-lab")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPublishFragmentWarns checks the deprecated command says where
// fragments went before it does anything, even when it then fails.
func TestPublishFragmentWarns(t *testing.T) {
	dir := t.TempDir()
	out := cmd(t, 1, "publish", "fragment", "-to=oci-layout://"+dir, "-address=acme/kind-compose/fragment/db",
		"-version=0.1.0", "-files="+filepath.Join(dir, "missing.tar"))
	if !strings.Contains(out, "publish fragment is deprecated") || !strings.Contains(out, "stack-fragments pack") {
		t.Fatalf("no deprecation warning:\n%s", out)
	}
}
