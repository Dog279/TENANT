// Package archtest holds the module's architecture tests (TEN-314): which
// packages may import which, checked against the source on every go test run.
// The rules and the checker live in rules.go, as plain code nothing imports;
// the tests load the import graph and hold the tree to them. The rules are
// documented, as a generated table, in docs/ARCHITECTURE.md §2. coverage.go
// measures how much of each provider's logging carries a catalogued event ID
// (logging v2), and holds catalogued packages to a ratchet. cores.go lists the
// verified cores, the security decisions a verifier checks, and holds them to
// their convention (docs/VERIFIED-CORES.md), and annotations.go holds what a
// core writes for the verifier to what cannot change the program Go builds.
// funclen.go, recursion.go and writeclose.go hold the tree to three of the
// coding rules at the top of CLAUDE.md: a function fits on a page, one that
// calls itself has a stated bound on its depth, and a file opened for writing
// has its Close checked.
package archtest
