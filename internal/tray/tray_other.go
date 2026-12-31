//go:build !windows

package tray

import "context"

// Supported reports whether native system tray integration is available on this OS.
func Supported() bool { return false }

func openBrowser(string) error { return nil }

// AutostartEnabled reports whether Windows Run-key autostart is enabled.
func AutostartEnabled() (bool, error) { return false, nil }

// SetAutostart is unsupported outside Windows.
func SetAutostart(bool) error { return ErrUnsupported }

// Run blocks until ctx is cancelled when running off Windows.
func Run(ctx context.Context, _ Config) error {
	<-ctx.Done()
	return nil
}
