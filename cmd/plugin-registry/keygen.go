// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/hashicorp/cli"

	"github.com/blairham/plugin-registry/devconfig"
	"github.com/blairham/plugin-registry/hostcmd"
	"github.com/blairham/plugin-registry/signature"
)

type keygenCommand struct{ ui cli.Ui }

func (c *keygenCommand) Synopsis() string { return "Make the local signing key for developer mode" }

func (c *keygenCommand) Help() string {
	return `Usage: plugin-registry dev keygen [-force]

  Writes an ECDSA P-256 key to $XDG_CONFIG_HOME/blairham/dev-key.pem (mode
  0600) and its public half beside it. Sign with publish -dev-key, and
  trust it in a host with "<host> dev trust <namespace> <public key>". Hosts
  trust it only for artifacts read from local layouts.

  -force  Replace an existing key.
`
}

func (c *keygenCommand) Run(args []string) int {
	var o struct {
		Force bool `long:"force"`
	}
	if rest, err := hostcmd.ParseFlags(&o, args); err != nil || len(rest) != 0 {
		c.ui.Error(c.Help())
		return 1
	}
	priv, pub, err := devconfig.KeyPaths()
	if err == nil {
		err = writeKey(priv, pub, o.Force)
	}
	if err != nil {
		c.ui.Error("dev keygen: " + err.Error())
		return 1
	}
	c.ui.Output(fmt.Sprintf("Wrote %s and %s.\nTrust it with: <host> dev trust <namespace> %s", priv, pub, pub))
	return 0
}

func writeKey(privPath, pubPath string, force bool) error {
	if _, err := os.Stat(privPath); err == nil && !force {
		return fmt.Errorf("%s exists; -force replaces it, and anything signed with it stops verifying", privPath)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	priv, pub, err := signature.GenerateKey()
	if err != nil {
		return err
	}
	if merr := os.MkdirAll(filepath.Dir(privPath), 0o700); merr != nil {
		return merr
	}
	if werr := os.WriteFile(privPath, priv, 0o600); werr != nil {
		return werr
	}
	return os.WriteFile(pubPath, pub, 0o644) //nolint:gosec // a public key
}

// publicKeyFor reads the public half beside a private key written by keygen,
// or derives it from the private key.
func publicKeyFor(privPath string) ([]byte, error) {
	b, err := os.ReadFile(privPath) //nolint:gosec // the key the user named
	if err != nil {
		return nil, err
	}
	kp, err := signature.LoadKeypair(b)
	if err != nil {
		return nil, err
	}
	pem, err := kp.GetPublicKeyPem()
	return []byte(pem), err
}
