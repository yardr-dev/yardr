//go:build !windows

package main

// drawScreen does nothing: a terminal takes the escape sequences the stand-in
// draws with as it is.
func drawScreen() {}
