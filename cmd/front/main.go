package main

import (
	"fmt"
	"os"

	"onionmail/internal/front"
)

func main() {
	s, err := front.NewServer()
	if err != nil {
		// Front-only mode: the entrypoint skips server generation while the
		// .env is unconfigured, so servers.d/<NICK>.conf may not exist. Run
		// the front without an onion address instead of exiting: dying here
		// killed the container right after "ready: front only" and made it
		// restart-loop.
		fmt.Fprintf(os.Stderr, "front: WARNING: %v\n", err)
		s, err = front.NewFrontOnly()
		if err != nil {
			fmt.Fprintln(os.Stderr, "front:", err)
			os.Exit(1)
		}
	}
	if err := s.Serve(); err != nil {
		fmt.Fprintln(os.Stderr, "front:", err)
		os.Exit(1)
	}
}
