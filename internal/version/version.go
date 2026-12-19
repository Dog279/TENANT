package version

import "runtime"

var (
	Version     = "0.0.1"
	Commit      = "unknown"
	BuildTime   = "unknown"
	Target      = runtime.GOOS + "/" + runtime.GOARCH
	Dirty       = "false"
	Repo        = ""
	ReleaseKeys = ""
)
