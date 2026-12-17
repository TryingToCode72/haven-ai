//go:build !windows

package main

import (
	"fmt"
	"log"
	"os"
)

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	log.Fatal(msg)
}

// runWindow: on Linux Haven opens in the web browser.
func runWindow(app *App, url string) bool { return false }
