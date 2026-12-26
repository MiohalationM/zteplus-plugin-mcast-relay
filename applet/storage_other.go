//go:build !linux && !darwin

package applet

// Only Linux router builds persist settings on the device.
func checkSpace(string, int) error { return nil }
