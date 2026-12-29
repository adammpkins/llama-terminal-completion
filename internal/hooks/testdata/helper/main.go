// Command helper stands in for a user's hook in the tests of package hooks:
// helper <mode> [file].
package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func main() {
	in, _ := io.ReadAll(os.Stdin)
	switch os.Args[1] {
	case "record":
		if err := os.WriteFile(os.Args[2], in, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "deny":
		fmt.Fprintln(os.Stderr, "secrets are off limits")
		os.Exit(2)
	case "crash":
		fmt.Fprintln(os.Stderr, "boom")
		os.Exit(1)
	case "sleep":
		time.Sleep(20 * time.Second)
	case "say":
		fmt.Println("lint: 2 warnings")
	case "flood":
		fmt.Print(strings.Repeat("x", 100000))
	}
}
