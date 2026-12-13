//go:build !windows

package winclip

// Empty is not available off Windows.
func Empty() error { return ErrUnsupported }
