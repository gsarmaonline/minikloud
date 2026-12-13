// Command mk is the minikloud command line.
package main

import (
	"os"

	"minikloud/internal/cli"
)

var version = "dev"

func main() { os.Exit(cli.Execute(version)) }
