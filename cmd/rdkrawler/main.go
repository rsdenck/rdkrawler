// Command rdkrawler is the RDKrawler CLI entrypoint.
package main

import (
	"os"

	"github.com/rsdenck/rdkrawler/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
