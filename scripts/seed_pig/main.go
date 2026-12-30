// Command seed_pig populates pig/durable.sqlite from a JSON array of
// pig.SeedConversation records read from stdin. Used by scripts/seed.py.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"wada-desktop-go/internal/backend/pig"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: seed_pig PIG_ROOT < conversations.json")
		os.Exit(2)
	}
	var convs []pig.SeedConversation
	if err := json.NewDecoder(os.Stdin).Decode(&convs); err != nil {
		fmt.Fprintf(os.Stderr, "seed_pig: decode stdin: %v\n", err)
		os.Exit(1)
	}
	if err := pig.Seed(context.Background(), os.Args[1], convs); err != nil {
		fmt.Fprintf(os.Stderr, "seed_pig: %v\n", err)
		os.Exit(1)
	}
}
