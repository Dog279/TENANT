package sandbox

// jobHelperMain has no Windows form yet: the Tenant-dies tests are Unix-only
// (job_unix_test.go); on Windows the Job Object's kill-on-close does that work.
func jobHelperMain(string) int { return 2 }
