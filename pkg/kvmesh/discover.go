package kvmesh

import (
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// SystemInterface descreve uma interface e seus endereços/gateways descobertos no kernel.
type SystemInterface struct {
	Name       string
	MTU        int
	IPv4CIDRs  []string
	IPv6CIDRs  []string
	DefaultGW4 string
	DefaultGW6 string
}

var (
	reNonSlug      = regexp.MustCompile(`[^a-z0-9-]+`)
	cgnatPrefix    = netip.MustParsePrefix("100.64.0.0/10")
	railLo4Prefix  = netip.MustParsePrefix("169.254.252.0/22")
	linkLocal4Pfx  = netip.MustParsePrefix("169.254.0.0/16")
	docIPv6Prefix  = netip.MustParsePrefix("2001:db8::/32")
	railULAPrefix  = netip.MustParsePrefix("fd00:169:254::/48")
	globalUnicast6 = netip.MustParsePrefix("2000::/3")
)

func shouldIgnoreInterface(name string) bool {
	if name == "" || name == "lo" {
		return true
	}
	ignoredPrefixes := []string{
		"docker", "br-", "veth", "cni", "virbr", "flannel", "cali", "kube", "wg-rail",
		"tunl0", "gre0", "gretap0", "erspan0", "ip6tnl0", "ip6gre0", "sit0", "ip_vti0", "ip6_vti0",
	}
	lower := strings.ToLower(name)
	for _, p := range ignoredPrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	if _, _, _, _, _, _, err := tunnels.ParseTunnelName(name); err == nil {
		return true
	}
	return false
}

func slugifyIface(name string) string {
	s := strings.ToLower(name)
	s = reNonSlug.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "if-" + s
	}
	if len(s) > 55 {
		s = s[:55]
	}
	return s
}

func isPublicIPv4(addr netip.Addr) bool {
	if !addr.Is4() || addr.IsLoopback() || addr.IsMulticast() || addr.IsUnspecified() ||
		addr.IsPrivate() || addr.IsLinkLocalUnicast() || cgnatPrefix.Contains(addr) || linkLocal4Pfx.Contains(addr) {
		return false
	}
	return true
}

func isGlobalPublicIPv6(addr netip.Addr) bool {
	if !addr.Is6() || addr.Is4In6() || addr.IsLoopback() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsPrivate() || docIPv6Prefix.Contains(addr) || railULAPrefix.Contains(addr) {
		return false
	}
	return globalUnicast6.Contains(addr)
}

// DiscoverVLinks inspeciona as interfaces do sistema operacional e gera /etc/railapp/vlinks/*.ini.
func DiscoverVLinks(vlinksDir string, force bool) ([]vlinks.VLink, error) {
	if vlinksDir == "" {
		vlinksDir = vlinks.DefaultVLinksDir
	}
	sysIfaces, err := inspectSystemInterfaces()
	if err != nil {
		return nil, err
	}
	return DiscoverFromSystemInterfaces(sysIfaces, vlinksDir, force)
}

// DiscoverFromSystemInterfaces gera manifestos VLink a partir de interfaces inspecionadas (testável em qualquer SO).
func DiscoverFromSystemInterfaces(sysIfaces []SystemInterface, vlinksDir string, force bool) ([]vlinks.VLink, error) {
	if err := os.MkdirAll(vlinksDir, 0o755); err != nil {
		return nil, err
	}
	existing, _ := vlinks.LoadVLinksDir(vlinksDir, false, nil)

	sort.Slice(sysIfaces, func(i, j int) bool {
		return sysIfaces[i].Name < sysIfaces[j].Name
	})

	var written []vlinks.VLink
	for _, sif := range sysIfaces {
		if shouldIgnoreInterface(sif.Name) {
			continue
		}
		baseSlug := slugifyIface(sif.Name)
		groupName := baseSlug
		mtu := sif.MTU
		if mtu < 576 || mtu > 9216 {
			mtu = 1500
		}

		// IPv4
		for idx, rawCIDR := range sif.IPv4CIDRs {
			cidr, ipStr, ok := vlinks.ParseCIDR(rawCIDR, 4)
			if !ok {
				continue
			}
			addr, _ := netip.ParseAddr(ipStr)
			if addr.IsLoopback() || linkLocal4Pfx.Contains(addr) || railLo4Prefix.Contains(addr) {
				continue
			}
			vtype := "lan4"
			netName := "lan-" + baseSlug
			dir := "both"
			gw := ""
			ep := ipStr
			if isPublicIPv4(addr) {
				vtype = "wan4"
				netName = "internet"
				gw = sif.DefaultGW4
			} else if sif.DefaultGW4 != "" {
				vtype = "nat4"
				netName = "internet"
				dir = "outbound"
				gw = sif.DefaultGW4
				ep = ""
			}

			name := baseSlug + "-v4"
			if idx > 0 {
				name = fmt.Sprintf("%s-v4-%d", baseSlug, idx+1)
			}
			if prev, exists := existing[name]; exists && !force {
				written = append(written, prev)
				break // preserva o primeiro vlink IPv4 existente na interface
			}
			uuidStr := ini.NewUUIDv7()
			if prev, exists := existing[name]; exists && prev.UUID != "" {
				uuidStr = prev.UUID
			}
			vl := vlinks.VLink{
				Name:        name,
				UUID:        uuidStr,
				Status:      "on",
				Type:        vtype,
				Network:     netName,
				Direction:   dir,
				Trusted:     false,
				Group:       groupName,
				Description: fmt.Sprintf("Auto-discovered IPv4 link on %s", sif.Name),
				Interface:   sif.Name,
				MTU:         mtu,
				Local:       cidr,
				Gateway:     gw,
				Bind:        ipStr,
				Endpoint:    ep,
				Protocols:   "all",
			}
			if err := vlinks.WriteVLinkINI(vlinksDir, vl); err != nil {
				return nil, err
			}
			written = append(written, vl)
			break // 1 vlink primário IPv4 por interface na descoberta automática
		}

		// IPv6
		if mtu >= 1280 {
			for idx, rawCIDR := range sif.IPv6CIDRs {
				cidr, ipStr, ok := vlinks.ParseCIDR(rawCIDR, 6)
				if !ok {
					continue
				}
				addr, _ := netip.ParseAddr(ipStr)
				if addr.IsLoopback() || addr.IsLinkLocalUnicast() || docIPv6Prefix.Contains(addr) || railULAPrefix.Contains(addr) {
					continue
				}
				vtype := ""
				netName := ""
				gw := ""
				if isGlobalPublicIPv6(addr) {
					vtype = "wan6"
					netName = "internet"
					gw = sif.DefaultGW6
				} else if addr.IsPrivate() {
					vtype = "lan6"
					netName = "lan-" + baseSlug
				} else {
					continue
				}

				name := baseSlug + "-v6"
				if idx > 0 {
					name = fmt.Sprintf("%s-v6-%d", baseSlug, idx+1)
				}
				if prev, exists := existing[name]; exists && !force {
					written = append(written, prev)
					break
				}
				uuidStr := ini.NewUUIDv7()
				if prev, exists := existing[name]; exists && prev.UUID != "" {
					uuidStr = prev.UUID
				}
				vl := vlinks.VLink{
					Name:        name,
					UUID:        uuidStr,
					Status:      "on",
					Type:        vtype,
					Network:     netName,
					Direction:   "both",
					Trusted:     false,
					Group:       groupName,
					Description: fmt.Sprintf("Auto-discovered IPv6 link on %s", sif.Name),
					Interface:   sif.Name,
					MTU:         mtu,
					Local:       cidr,
					Gateway:     gw,
					Bind:        ipStr,
					Endpoint:    ipStr,
					Protocols:   "all",
				}
				if err := vlinks.WriteVLinkINI(vlinksDir, vl); err != nil {
					return nil, err
				}
				written = append(written, vl)
				break
			}
		}
	}

	return written, nil
}
