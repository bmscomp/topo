// Command kubectl-topo is a kubectl plugin that shows cluster and application topology.
package main

import "fmt"

var version = "dev" // set with -ldflags "-X main.version=..."

func main() {
	fmt.Println("kubectl-topo", version)
}
