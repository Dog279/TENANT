# Contributing

Thank you for helping. Tenant is one Go program with no CGO; everything builds and tests with
the Go toolchain alone.

## Before you start

- For anything larger than a small fix, open an issue first, so the approach can be agreed
  before you write it.
- A security problem is never an issue or a pull request: report it as [SECURITY.md](SECURITY.md)
  says.
- [CLAUDE.md](CLAUDE.md) opens with the rules the code follows (short functions, no recursion,
  every error checked, every loop bounded, no comments in Go files). Tests in `internal/archtest`
  hold several of them.

## Making the change

```sh
go build ./...
go vet ./...
go test ./...
```

- Add a test that fails without your change.
- Run `gofmt`, and `sh scripts/lint.sh` if you have the linters it names.
- If you add, move or remove Go files or tests, regenerate the counts in `docs/ARCHITECTURE.md`:
  `go run ./scripts/docfacts -write docs/ARCHITECTURE.md`, from a clean checkout of your branch.
- Add a line to `CHANGELOG.md` under **Unreleased** for anything a user would notice.

## Documentation

The reference users read is the documentation site, built from
[findtime-net](https://github.com/Dog279/findtime-net) (`tenant-docs/src/`). A change a user can
see or type, such as a command, a flag, a setting or a dashboard page, changes its page there in a
pull request that links yours. If you cannot do that part, say so in your pull request and it
will be done for you.

## Review

Every change goes through a pull request with the checks green. A change to approvals, the
updater, the fleet or the screen tools, or one that adds a new way in, gets a second review
before it merges.
