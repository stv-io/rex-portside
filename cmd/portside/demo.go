//go:build demo

package main

import "time"

// For docs/demo.py: the panel as shipped, except that it looks more often and has a
// made-up address on the local network.
func init() {
	refresh = 300 * time.Millisecond
	lanIP = func() string { return "192.168.1.20" }
}
