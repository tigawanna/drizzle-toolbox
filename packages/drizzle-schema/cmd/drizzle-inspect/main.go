// Command drizzle-inspect prints what the loader sees in a project, as JSON.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	schema "github.com/tigawanna/drizzle-toolbox/packages/drizzle-schema"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: drizzle-inspect <drizzle.config.ts | folder | schema.ts>")
		os.Exit(2)
	}
	project, err := schema.Load(os.Args[1], nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	if err := out.Encode(project); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
