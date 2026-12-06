// Command yangctl is a read-only, schema-driven NETCONF explorer.
package main

import (
	"os"

	"github.com/rogersacchelli/yangctl/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
}
