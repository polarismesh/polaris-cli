package main

import (
	"os"

	"github.com/polarismesh/airegistry-cli/internal/cli"
)

func main() {
	os.Exit(cli.Execute(cli.DefaultApp(), os.Args[1:]))
}
