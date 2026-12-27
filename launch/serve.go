// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package launch

import (
	"os"

	hclog "github.com/hashicorp/go-hclog"
	goplugin "github.com/hashicorp/go-plugin"

	"github.com/blairham/plugin-registry/family"
)

// Serve is the plugin's side: it serves impl, the family's go-plugin adapter
// with the plugin's implementation set, under dispense at protocol version
// protocol, and returns when the host is done with it. A plugin that serves
// several versions passes them all in versioned instead (impl is then
// ignored).
//
// The family here is the plugin's view: its cookie and name. Its Protocols
// are not read.
func Serve(f family.Family, protocol int, dispense string, impl goplugin.Plugin, versioned map[int]goplugin.PluginSet) {
	if versioned == nil {
		versioned = map[int]goplugin.PluginSet{protocol: {dispense: impl}}
	}
	goplugin.Serve(&goplugin.ServeConfig{
		HandshakeConfig: goplugin.HandshakeConfig{
			ProtocolVersion:  uint(protocol), //nolint:gosec // a protocol version is 1 or more
			MagicCookieKey:   f.Cookie.Key,
			MagicCookieValue: f.Cookie.Value,
		},
		VersionedPlugins: versioned,
		GRPCServer:       goplugin.DefaultGRPCServer,
		Logger:           hclog.NewNullLogger(),
	})
}

// Launched reports whether a host launched this process as a plugin of the
// family: its cookie is set. A binary that is also a command line uses it to
// choose which it is.
func Launched(f family.Family) bool {
	return f.Cookie.Key != "" && os.Getenv(f.Cookie.Key) == f.Cookie.Value
}
