//go:build !darwin && !freebsd && !linux

package daemonclient

import "errors"

func socketPeerUID(fd int) (int, error) {
	return 0, errors.New("Unix runtime socket peer credentials are unavailable on this platform")
}
