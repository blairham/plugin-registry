// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package devconfig_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/signature"
)

func TestPath(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("KIND_COMPOSE_DEV_OVERRIDES", "")
	if p, _ := devconfig.Path("kind-compose"); p != filepath.Join(cfg, "kind-compose", "dev.yaml") {
		t.Fatalf("Path = %q", p)
	}
	other := filepath.Join(t.TempDir(), "shell.yaml")
	t.Setenv("KIND_COMPOSE_DEV_OVERRIDES", other)
	if p, _ := devconfig.Path("kind-compose"); p != other {
		t.Fatalf("Path with the env var = %q; want %q", p, other)
	}
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "dev.yaml")
	f, err := devconfig.Load(p)
	if err != nil || len(f.Overrides) != 0 {
		t.Fatalf("Load(missing) = %+v, %v", f, err)
	}
	if err = f.Link("chaos-lab/provider/x", filepath.Join(dir, "nope")); err == nil {
		t.Fatal("linked a path that does not exist")
	}
	if err = f.Link("chaos-lab/provider/x", dir); err != nil {
		t.Fatal(err)
	}
	_, pub, err := signature.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	kp := filepath.Join(dir, "dev.pub.pem")
	if err = os.WriteFile(kp, pub, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = f.Trust("acme", kp); err != nil {
		t.Fatal(err)
	}
	if err = f.Trust("acme", filepath.Join(dir, "sub")); err == nil {
		t.Fatal("trusted something that is not a key")
	}
	if err = f.Save(p); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("dev file mode %v; want 0600", st.Mode().Perm())
	}
	g, err := devconfig.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := g.TrustedKeys()
	if err != nil || len(keys) != 1 || g.Overrides["chaos-lab/provider/x"] != dir {
		t.Fatalf("reloaded %+v, keys %d, %v", g, len(keys), err)
	}
	if !g.Unlink("chaos-lab/provider/x") || g.Unlink("chaos-lab/provider/x") {
		t.Fatal("Unlink did not report correctly")
	}
	if err = os.WriteFile(p, []byte("aliases: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = devconfig.Load(p); err == nil {
		t.Fatal("Load accepted an unknown field")
	}
}
