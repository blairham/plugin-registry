// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command gen fetches the Sigstore public-good trusted root through TUF and
// writes it to the file named by its argument. Run by `go generate ./trustroot`.
package main

import (
	"fmt"
	"os"

	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gen <output file>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	dir, err := os.MkdirTemp("", "trustroot-tuf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // scratch
	c, err := tuf.New(tuf.DefaultOptions().WithCachePath(dir))
	if err != nil {
		return err
	}
	b, err := c.GetTarget("trusted_root.json")
	if err != nil {
		return err
	}
	if _, err = root.NewTrustedRootFromJSON(b); err != nil {
		return fmt.Errorf("fetched trusted root does not parse: %w", err)
	}
	return os.WriteFile(out, b, 0o644) //nolint:gosec // committed source file
}
