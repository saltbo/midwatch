package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionFromBuildInfo(t *testing.T) {
	tests := []struct {
		name, module, want string
	}{
		{"release", "v0.2.0", "0.2.0"},
		{"pseudo", "v0.2.0-0.20261223000000-0123456789ab", "dev"},
		{"dirty", "v0.2.0+dirty", "dev"},
		{"devel", "(devel)", "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := versionFromBuildInfo(&debug.BuildInfo{Main: debug.Module{Version: tt.module}}, true)
			if got != tt.want {
				t.Fatalf("versionFromBuildInfo(%q) = %q, want %q", tt.module, got, tt.want)
			}
		})
	}
}

func TestCurrentVersionHonorsBuildFlag(t *testing.T) {
	old := version
	version = "1.2.3"
	t.Cleanup(func() { version = old })
	if got := currentVersion(); got != "1.2.3" {
		t.Fatalf("currentVersion() = %q, want build flag", got)
	}
}
