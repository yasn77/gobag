package version

import (
	"fmt"
	"runtime"
)

var (
	// Version is the semantic version injected via -ldflags.
	Version = "dev"
	// Commit is the short Git commit SHA injected via -ldflags.
	Commit = "none"
	// Date is the UTC build timestamp injected via -ldflags.
	Date = "unknown"
)

// Info describes build metadata for gobag.
type Info struct {
	Version   string `json:"version" yaml:"version"`
	Commit    string `json:"commit" yaml:"commit"`
	Date      string `json:"date" yaml:"date"`
	GoVersion string `json:"go_version" yaml:"go_version"`
	OS        string `json:"os" yaml:"os"`
	Arch      string `json:"arch" yaml:"arch"`
}

// Current returns the build metadata for the running binary.
func Current() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		Date:      Date,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

// String returns a concise human-readable version line.
func (i Info) String() string {
	return fmt.Sprintf("gobag %s (commit %s, built %s, %s %s/%s)",
		i.Version, i.Commit, i.Date, i.GoVersion, i.OS, i.Arch)
}
