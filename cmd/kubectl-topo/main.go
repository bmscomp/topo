// Command kubectl-topo is a kubectl plugin that shows cluster and application topology.
package main

import (
	"errors"
	"fmt"
	"os"

	"k8s.io/cli-runtime/pkg/genericiooptions"

	"github.com/bmscomp/kubectl-topo/internal/cli"
)

var version = "dev" // set with -ldflags "-X main.version=..."

// main exits 0 on success and iso, 1 when compare finds the clusters not iso, 2 on error.
func main() {
	cmd := cli.NewRoot(genericiooptions.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}, nil)
	cmd.Version = version
	err := cmd.Execute()
	if errors.Is(err, cli.ErrNotIso) {
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(2)
	}
}
