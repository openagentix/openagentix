// Command oa-registry helps with the governed registry (ADR 0033) outside the cluster.
//
//	oa-registry hash [--canonical] <file|->   print the content hash of a ToolServerVersion or ToolProfileVersion
//
// The hash is of the spec as the API server will store it: null values are dropped and a field that the schema does not know is refused. The same function
// runs in the controller and is checked against the chart's template for the seeded items.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/openagentix/openagentix/tools/oa-registry/internal/version"
)

const usage = "usage: oa-registry hash [--canonical] <file|->\n"

func main() { os.Exit(Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

// Run is main with its streams, for tests. Exit codes: 0 done, 1 the object is refused, 2 the command line or the file cannot be used.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "hash" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	args = args[1:]
	canonical := false
	if len(args) > 0 && args[0] == "--canonical" {
		canonical, args = true, args[1:]
	}
	if len(args) != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var in io.Reader = stdin
	if args[0] != "-" {
		f, err := os.Open(args[0])
		if err != nil {
			fmt.Fprintf(stderr, "oa-registry: %v\n", err)
			return 2
		}
		defer f.Close()
		in = f
	}
	b, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil {
		fmt.Fprintf(stderr, "oa-registry: %v\n", err)
		return 2
	}
	hash, canon, err := version.Hash(b)
	if err != nil {
		fmt.Fprintf(stderr, "oa-registry: %v\n", err)
		return 1
	}
	if canonical {
		fmt.Fprintln(stdout, canon)
	}
	fmt.Fprintln(stdout, hash)
	return 0
}
