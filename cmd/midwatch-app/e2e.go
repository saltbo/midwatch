//go:build e2e

package main

// A test build can be driven from outside, at the socket named by
// MYGO_AUTOMATION.
import _ "github.com/egoist/mygo/plugins/automation"
