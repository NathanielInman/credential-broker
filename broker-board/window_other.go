//go:build !linux

package main

import (
	"fmt"
	"os"

	"github.com/NathanielInman/credential-broker/broker-board/outside"
)

// The panel is a Wayland layer-shell surface; macOS (a menu bar extra) and
// Windows (a tray flyout) are planned.

func platformInit() {
	fmt.Fprintln(os.Stderr, "broker-board: the Signal Box panel runs on Linux with Wayland for now")
	os.Exit(1)
}

func protocolOut() (*os.File, error) { return os.Stdout, nil }
func newWindow(string)               {}
func runWindow()                     {}
func quitWindow()                    {}
func hideWindow()                    {}
func showWindow(string)              {}
func evalPage(string)                {}

type layerWindow struct{}

func (layerWindow) SetInput(outside.Input, []outside.Rect) {}
func (layerWindow) SetKeyboard(outside.Keyboard)           {}
func (layerWindow) HasTouch() bool                         { return false }
