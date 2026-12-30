package main

import (
	"context"
	"fmt"
	"os"

	"github.com/vocamash/cli/internal/client"
)

var version = "dev"

func main() {
	if err := client.Run(context.Background(), os.Args[1:], version); err != nil {
		fmt.Fprintln(os.Stderr, "vcm:", err)
		os.Exit(1)
	}
}
