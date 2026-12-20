//go:build !darwin

package main

const overlaySupported = false

func overlayCmd(args []string) error {
	return errOverlayUnsupported
}
