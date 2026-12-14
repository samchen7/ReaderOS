//go:build !linux

package hal

import "errors"

// OpenRealInput is only available on Linux.
func OpenRealInput(c Config, physW, physH int) (Input, []string, error) {
	return nil, nil, errors.New("evdev input needs Linux; use the simulated input")
}
