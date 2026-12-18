// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Package trustroot holds the Sigstore public-good trusted root, embedded so
// that verifying a signature needs no network. It is refreshed by
// `go generate ./trustroot`, which fetches it through Sigstore's TUF
// repository (verified from the TUF root sigstore-go ships), and by each
// release. A host can load a newer one from a file for a machine that cannot
// reach the network.
package trustroot

import (
	_ "embed"
	"fmt"
	"os"

	"github.com/sigstore/sigstore-go/pkg/root"
)

//go:generate go run ./gen trusted_root.json

//go:embed trusted_root.json
var embedded []byte

// Default returns the embedded trusted root.
func Default() (*root.TrustedRoot, error) {
	tr, err := root.NewTrustedRootFromJSON(embedded)
	if err != nil {
		return nil, fmt.Errorf("embedded trusted root: %w", err)
	}
	return tr, nil
}

// FromFile reads a trusted root from path: `<host> trust-root update --from`.
func FromFile(path string) (*root.TrustedRoot, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the user names the file
	if err != nil {
		return nil, err
	}
	tr, err := root.NewTrustedRootFromJSON(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return tr, nil
}
