package storage

import "flag"

// runningUnderGoTest reports whether this process is a `go test` binary. The
// test-only store hooks (SetTestExecutionSlot, synthetic slot-0 lease names)
// are refused otherwise. It reads the flag the testing package registers
// before any test runs instead of importing testing, which would link the
// testing package into production binaries.
func runningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}
