//go:build !linux

package kvmesh

import (
	"fmt"
	"net"
)

func inspectSystemInterfaces() ([]SystemInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []SystemInterface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || shouldIgnoreInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		si := SystemInterface{
			Name: iface.Name,
			MTU:  iface.MTU,
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ones, _ := ipNet.Mask.Size()
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				si.IPv4CIDRs = append(si.IPv4CIDRs, fmt.Sprintf("%s/%d", ip4.String(), ones))
			} else {
				si.IPv6CIDRs = append(si.IPv6CIDRs, fmt.Sprintf("%s/%d", ipNet.IP.String(), ones))
			}
		}
		if len(si.IPv4CIDRs) > 0 || len(si.IPv6CIDRs) > 0 {
			out = append(out, si)
		}
	}
	return out, nil
}
