// Command axottle-subscription-page writes the Remnawave frontend tar.gz to stdout.
package main

import (
	"log"
	"os"

	"github.com/looksmm/AxottleV2/internal/subpage/horizon"
)

func main() {
	if err := horizon.Archive(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
