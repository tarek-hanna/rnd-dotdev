package main

import (
	"os"

	"dotdev/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
