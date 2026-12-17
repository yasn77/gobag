package version

import (
	"strings"
	"testing"
)

func TestCurrentAndString(t *testing.T) {
	info := Current()
	if info.Version == "" || info.GoVersion == "" || info.OS == "" || info.Arch == "" {
		t.Fatalf("expected populated version info, got %+v", info)
	}
	s := info.String()
	if !strings.Contains(s, "gobag ") || !strings.Contains(s, info.Version) {
		t.Fatalf("unexpected version string: %q", s)
	}
}
