// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

// Command plugin-registry publishes plugins and builds the plugin index. Hosts
// never need it: they embed the module. Release workflows run publish, the
// index workflow runs index build, and plugin authors run dev keygen once to
// test the publish path locally.
package main

import (
	"io"
	"os"

	"github.com/hashicorp/cli"
)

// Version is stamped via -ldflags at build time.
var Version = "dev"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	ui := &cli.BasicUi{Writer: out, ErrorWriter: errOut}
	c := &cli.CLI{
		Name:    "plugin-registry",
		Version: Version,
		Args:    args,
		Commands: map[string]cli.CommandFactory{
			"publish":          func() (cli.Command, error) { return &publishCommand{ui: ui}, nil },
			"publish fragment": func() (cli.Command, error) { return &publishFragmentCommand{ui: ui}, nil },
			"index build":      func() (cli.Command, error) { return &indexBuildCommand{ui: ui, out: out}, nil },
			"dev keygen":       func() (cli.Command, error) { return &keygenCommand{ui: ui}, nil },
		},
		HelpWriter:  out,
		ErrorWriter: errOut,
	}
	code, err := c.Run()
	if err != nil {
		ui.Error(err.Error())
		return 1
	}
	return code
}
