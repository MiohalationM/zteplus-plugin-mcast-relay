//go:build !linux

package applet

import (
	"errors"
	"net/netip"
)

// Non-Linux builds are for the offline rpkg dev console only.
func join(string, netip.AddrPort) (source, error) {
	return nil, errors.New("组播接收需要 Linux")
}
