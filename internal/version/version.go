package version

import (
	"fmt"
	"runtime"
)

// Build-time version metadata populated via -ldflags.
var (
	Version   = "0.1.0"
	Commit    = "none"
	BuildDate = "unknown"
)

// String returns a formatted version summary including Go runtime and platform info.
func String() string {
	return fmt.Sprintf(
		"dotdev %s (commit: %s, built: %s, %s, %s/%s)",
		Version,
		Commit,
		BuildDate,
		runtime.Version(),
		runtime.GOOS,
		runtime.GOARCH,
	)
}
