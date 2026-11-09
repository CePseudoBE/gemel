// Command gemel runs the Gemel digital twin runtime.
package main

import (
	"fmt"
	"os"
)

// Overridden at build time with -ldflags -X.
var (
	version = "dev"
	commit  = "none"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("gemel %s (%s)\n", version, commit)
		return
	}
	fmt.Fprintln(os.Stderr, "gemel: nothing to run yet (milestone M0 in progress). Try: gemel version")
	os.Exit(1)
}
