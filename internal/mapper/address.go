package mapper

import (
	"fmt"
	"math"
	"net/netip"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
)

// mapAddress stores a socket address as IPv6 (IPv4-mapped) plus port. A
// missing or non-socket address (pipe, internal listener) leaves the defaults
// `::` and 0.
func mapAddress(src *corev3.Address, addr *netip.Addr, port *uint16) error {
	*addr = netip.IPv6Unspecified()
	sa := src.GetSocketAddress()
	if sa == nil {
		return nil
	}
	ip, err := netip.ParseAddr(sa.GetAddress())
	if err != nil {
		return fmt.Errorf("invalid IP %q", sa.GetAddress())
	}
	p := sa.GetPortValue()
	if p > math.MaxUint16 {
		return fmt.Errorf("invalid port %d", p)
	}
	*addr = netip.AddrFrom16(ip.As16())
	*port = uint16(p)
	return nil
}
