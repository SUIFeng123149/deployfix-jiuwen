//go:build !clientgui

package main

// The console build remains useful for development and shell diagnostics.
func main() {
	runClientMain()
}
