// Command ddup is the DDUP v2 entrypoint. M1 provides only a minimal
// compilable foundation; the full CLI surface arrives in M3.
package main

import (
	"fmt"
	"os"
)

const version = "2.0.0-dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Printf("ddup %s (foundation)\n", version)
			return
		}
	}
	fmt.Printf("ddup %s (foundation build — CLI arrives in M3)\n", version)
}
