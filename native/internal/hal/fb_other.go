//go:build !linux

package hal

import "errors"

// OpenDisplay is only available on Linux; other systems use the simulator.
func OpenDisplay(c Config, kindle bool) (Display, error) {
	return nil, errors.New("the framebuffer display needs Linux; use the simulated display")
}
