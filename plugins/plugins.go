// Package plugins holds the plugins Midwatch comes with.
package plugins

import "embed"

// FS has a directory for each plugin.
//
//go:embed */plugin.json */main.ts
var FS embed.FS
