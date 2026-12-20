// Package version reports build metadata supplied by the linker.
package version

import "fmt"

var (
	version = "dev"
	commit  = "unknown"
)

// Print writes the command name, version, and Git revision.
func Print(command string) {
	fmt.Printf("%s %s (%s)\n", command, version, commit)
}
