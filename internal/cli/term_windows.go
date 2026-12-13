//go:build windows

package cli

// onResize does nothing on Windows: the terminal keeps the size it started with.
func onResize(f func()) (stop func()) { return func() {} }
