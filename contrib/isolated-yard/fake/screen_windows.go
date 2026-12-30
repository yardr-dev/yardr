package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// drawScreen has the console take the escape sequences the stand-in draws
// with: one of Windows prints them as text until a program asks for this.
func drawScreen() {
	h := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) == nil {
		_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
}
