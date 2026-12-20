package main

import (
	"os"

	"github.com/dacsang97/gorca/internal/orcacli"
)

func main() {
	_ = os.Setenv("GORCA_CLI_COMMAND", "gorca")
	os.Exit(orcacli.Main())
}
