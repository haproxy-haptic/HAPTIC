package buildinfo

// version is the running binary's release version.
var version = "dev"

// SetVersion records the running binary's version. Call it before any other
// goroutine reads Version.
func SetVersion(value string) { version = value }

// Version returns the running binary's version, "dev" when SetVersion was not called.
func Version() string { return version }
