The container job supervisor (../supervisor), built for linux/amd64 and
linux/arm64 by `go generate ./internal/sandbox`. The binaries are not in the
repository: release builds generate them first (.goreleaser.yaml), and a Tenant
built without them refuses container background jobs and says how to fix it.
