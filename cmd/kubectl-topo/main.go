// Command kubectl-topo is a kubectl plugin that shows cluster and application topology.
package main

import (
	"errors"
	"fmt"
	"os"
	"runtime/debug"

	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/client-go/kubernetes"

	"github.com/bmscomp/topo/internal/cli"
)

var version = "dev" // set with -ldflags "-X main.version=..."; go install leaves it, so main reads the module version

func main() {
	if bi, ok := debug.ReadBuildInfo(); ok && version == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = bi.Main.Version
	}
	os.Exit(run(os.Args[1:], genericiooptions.IOStreams{In: os.Stdin, Out: os.Stdout, ErrOut: os.Stderr}, nil))
}

// run executes kubectl-topo args and returns the exit code: 0 on success and iso,
// 1 when compare finds the clusters not iso, check finds a defect or verify finds a file changed, 2 on error.
// newClient is as in cli.NewRoot.
func run(args []string, streams genericiooptions.IOStreams, newClient func(context string) (kubernetes.Interface, error)) int {
	cmd := cli.NewRoot(streams, newClient, nil)
	cmd.Version = version
	cmd.SetArgs(args)
	err := cmd.Execute()
	if errors.Is(err, cli.ErrNotIso) || errors.Is(err, cli.ErrFindings) || errors.Is(err, cli.ErrNotVerified) {
		return 1
	}
	if err != nil {
		fmt.Fprintln(streams.ErrOut, "Error:", err)
		return 2
	}
	return 0
}
