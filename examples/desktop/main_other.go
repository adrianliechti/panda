//go:build !darwin && !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "This example opens a native window: it runs on macOS and Windows.")
	os.Exit(1)
}
