//go:build !darwin

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "This example opens a Cocoa window: it runs on macOS only.")
	os.Exit(1)
}
