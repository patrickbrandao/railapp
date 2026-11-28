//go:build linux

package kvmesh

import (
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
)

func inspectSystemInterfaces() ([]SystemInterface, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}

	gw4ByIdx := make(map[int]string)
	if routes4, rErr := netlink.RouteList(nil, netlink.FAMILY_V4); rErr == nil {
		for _, rt := range routes4 {
			if isDefaultRoute(rt.Dst) && rt.Gw != nil && rt.LinkIndex > 0 {
				if _, exists := gw4ByIdx[rt.LinkIndex]; !exists {
					gw4ByIdx[rt.LinkIndex] = rt.Gw.String()
				}
			}
		}
	}

	gw6ByIdx := make(map[int]string)
	if routes6, rErr := netlink.RouteList(nil, netlink.FAMILY_V6); rErr == nil {
		for _, rt := range routes6 {
			if isDefaultRoute(rt.Dst) && rt.Gw != nil && rt.LinkIndex > 0 {
				if _, exists := gw6ByIdx[rt.LinkIndex]; !exists {
					gw6ByIdx[rt.LinkIndex] = rt.Gw.String()
				}
			}
		}
	}

	var out []SystemInterface
	for _, lnk := range links {
		attrs := lnk.Attrs()
		if attrs == nil {
			continue
		}
		if attrs.Flags&net.FlagUp == 0 {
			continue
		}
		if shouldIgnoreInterface(attrs.Name) {
			continue
		}

		si := SystemInterface{
			Name:       attrs.Name,
			MTU:        attrs.MTU,
			DefaultGW4: gw4ByIdx[attrs.Index],
			DefaultGW6: gw6ByIdx[attrs.Index],
		}

		if addrs4, aErr := netlink.AddrList(lnk, netlink.FAMILY_V4); aErr == nil {
			for _, a := range addrs4 {
				if a.IPNet == nil || a.IP == nil || a.IP.To4() == nil {
					continue
				}
				ones, _ := a.IPNet.Mask.Size()
				si.IPv4CIDRs = append(si.IPv4CIDRs, fmt.Sprintf("%s/%d", a.IP.To4().String(), ones))
			}
		}
		if addrs6, aErr := netlink.AddrList(lnk, netlink.FAMILY_V6); aErr == nil {
			for _, a := range addrs6 {
				if a.IPNet == nil || a.IP == nil || a.IP.To4() != nil {
					continue
				}
				ones, _ := a.IPNet.Mask.Size()
				si.IPv6CIDRs = append(si.IPv6CIDRs, fmt.Sprintf("%s/%d", a.IP.String(), ones))
			}
		}

		if len(si.IPv4CIDRs) > 0 || len(si.IPv6CIDRs) > 0 {
			out = append(out, si)
		}
	}
	return out, nil
}

func isDefaultRoute(dst *net.IPNet) bool {
	if dst == nil {
		return true
	}
	ones, _ := dst.Mask.Size()
	return ones == 0
}
