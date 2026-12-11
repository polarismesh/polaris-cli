package main

import (
	"os"

	"github.com/polarismesh/polaris-cli/internal/cli"
)

func main() {
	os.Exit(cli.Execute(cli.DefaultApp(), os.Args[1:]))
}
