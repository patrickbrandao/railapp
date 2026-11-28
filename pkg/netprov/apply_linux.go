//go:build linux

package netprov

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

var (
	railLo4Block = netip.MustParsePrefix("169.254.252.0/22")
	railLo6Block = netip.MustParsePrefix("fd00:169:254:255::/64")
)

// ReconcileKernel reconcilia de forma idempotente loopbacks lo4/lo6 e interfaces de túnel no kernel Linux.
func ReconcileKernel(etcDir, machineIDPath string, logf func(string, ...any)) (DesiredState, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	localSrv, err := servers.LoadLocalServer(filepath.Join(etcDir, "server.ini"), machineIDPath, false, nil)
	if err != nil {
		return DesiredState{}, err
	}
	vls, _ := vlinks.LoadVLinksDir(filepath.Join(etcDir, "vlinks"), false, nil)
	tuns, _ := tunnels.LoadTunnelsDir(filepath.Join(etcDir, "tunnels"), false, nil)

	links, err := netlink.LinkList()
	if err != nil {
		return DesiredState{}, fmt.Errorf("netlink.LinkList: %w", err)
	}
	var existingNames []string
	for _, l := range links {
		if l.Attrs() != nil {
			existingNames = append(existingNames, l.Attrs().Name)
		}
	}

	st := BuildDesiredState(localSrv, vls, tuns, existingNames)
	for _, msg := range st.NotImplemented {
		logf("WARN %s", msg)
	}

	// 1. Remove interfaces de túnel órfãs ou desativadas
	for _, delName := range st.DeleteIfaces {
		lnk, lErr := netlink.LinkByName(delName)
		if lErr != nil {
			continue
		}
		_ = netlink.LinkSetDown(lnk)
		if dErr := netlink.LinkDel(lnk); dErr != nil {
			logf("failed to delete stale tunnel interface %s: %v", delName, dErr)
		} else {
			logf("deleted stale tunnel interface %s", delName)
		}
	}

	// 2. Reconcilia loopbacks lo4/32 e lo6/128 na interface lo
	if err := reconcileLoopback(st.Lo4CIDR, st.Lo6CIDR, logf); err != nil {
		logf("loopback reconcile error: %v", err)
	}

	// 3. Reconcilia túneis ativos elegíveis
	var wgClient *wgctrl.Client
	defer func() {
		if wgClient != nil {
			_ = wgClient.Close()
		}
	}()

	for _, dt := range st.Tunnels {
		switch dt.Type {
		case "direct4", "direct6":
			if dt.LocalInterface != "" {
				if _, lErr := netlink.LinkByName(dt.LocalInterface); lErr != nil {
					logf("direct link %s: physical interface %s not found: %v", dt.Name, dt.LocalInterface, lErr)
				}
			}
		case "wireguard4", "wireguard6":
			if wgClient == nil {
				wgClient, err = wgctrl.New()
				if err != nil {
					logf("wgctrl.New failed: %v", err)
					continue
				}
			}
			if err := reconcileWireGuard(wgClient, dt, logf); err != nil {
				logf("tunnel %s (%s) reconcile error: %v", dt.Name, dt.Type, err)
			}
		default:
			if err := reconcileNetlinkTunnel(dt, logf); err != nil {
				logf("tunnel %s (%s) reconcile error: %v", dt.Name, dt.Type, err)
			}
		}
	}

	return st, nil
}

func reconcileLoopback(lo4CIDR, lo6CIDR string, logf func(string, ...any)) error {
	loLink, err := netlink.LinkByName("lo")
	if err != nil {
		return err
	}

	// Remove eventuais endereços RailApp antigos em 169.254.252.0/22 ou fd00:169:254:255::/64 diferentes do atual
	addrs, err := netlink.AddrList(loLink, netlink.FAMILY_ALL)
	if err == nil {
		hasLo4, hasLo6 := false, false
		for _, a := range addrs {
			if a.IPNet == nil || a.IP == nil {
				continue
			}
			ones, _ := a.IPNet.Mask.Size()
			cidrStr := fmt.Sprintf("%s/%d", a.IP.String(), ones)
			if addr, ok := netip.AddrFromSlice(a.IP); ok {
				addr = addr.Unmap()
				if addr.Is4() && railLo4Block.Contains(addr) {
					if cidrStr == lo4CIDR {
						hasLo4 = true
					} else {
						_ = netlink.AddrDel(loLink, &a)
						logf("removed obsolete RailApp lo4 %s from lo", cidrStr)
					}
				} else if addr.Is6() && railLo6Block.Contains(addr) {
					if cidrStr == lo6CIDR {
						hasLo6 = true
					} else {
						_ = netlink.AddrDel(loLink, &a)
						logf("removed obsolete RailApp lo6 %s from lo", cidrStr)
					}
				}
			}
		}
		if lo4CIDR != "" && !hasLo4 {
			if ipNet, pErr := ParseCIDRNet(lo4CIDR); pErr == nil {
				if err := netlink.AddrReplace(loLink, &netlink.Addr{IPNet: ipNet}); err != nil {
					return err
				}
				logf("configured lo4 %s on lo", lo4CIDR)
			}
		}
		if lo6CIDR != "" && !hasLo6 {
			if ipNet, pErr := ParseCIDRNet(lo6CIDR); pErr == nil {
				if err := netlink.AddrReplace(loLink, &netlink.Addr{IPNet: ipNet}); err != nil {
					return err
				}
				logf("configured lo6 %s on lo", lo6CIDR)
			}
		}
	}
	return nil
}

func setAddrGenModeNone(ifName string) {
	sysctlPath := filepath.Join("/proc/sys/net/ipv6/conf", ifName, "addr_gen_mode")
	_ = os.WriteFile(sysctlPath, []byte("1\n"), 0o644)
}

func reconcileTunnelAddressesAndUp(lnk netlink.Link, dt DesiredTunnel, logf func(string, ...any)) error {
	if lnk.Attrs() != nil && lnk.Attrs().MTU != dt.MTU && dt.MTU > 0 {
		if err := netlink.LinkSetMTU(lnk, dt.MTU); err != nil {
			return fmt.Errorf("LinkSetMTU(%d): %w", dt.MTU, err)
		}
	}

	setAddrGenModeNone(dt.Name)

	wanted := make(map[string]*net.IPNet)
	for _, cidr := range []string{dt.InnerIPv4CIDR, dt.InnerIPv6CIDR, dt.InnerLLv6CIDR} {
		if cidr == "" {
			continue
		}
		ipNet, err := ParseCIDRNet(cidr)
		if err != nil {
			continue
		}
		ones, _ := ipNet.Mask.Size()
		canon := fmt.Sprintf("%s/%d", ipNet.IP.String(), ones)
		wanted[canon] = ipNet
	}

	curAddrs, err := netlink.AddrList(lnk, netlink.FAMILY_ALL)
	if err == nil {
		present := make(map[string]bool)
		for _, a := range curAddrs {
			if a.IPNet == nil || a.IP == nil {
				continue
			}
			ones, _ := a.IPNet.Mask.Size()
			canon := fmt.Sprintf("%s/%d", a.IP.String(), ones)
			if _, ok := wanted[canon]; ok {
				present[canon] = true
			} else {
				_ = netlink.AddrDel(lnk, &a)
			}
		}
		for canon, ipNet := range wanted {
			if !present[canon] {
				addr := &netlink.Addr{IPNet: ipNet}
				if err := netlink.AddrReplace(lnk, addr); err != nil {
					return fmt.Errorf("AddrReplace(%s): %w", canon, err)
				}
			}
		}
	}

	if lnk.Attrs() == nil || lnk.Attrs().Flags&net.FlagUp == 0 {
		if err := netlink.LinkSetUp(lnk); err != nil {
			return fmt.Errorf("LinkSetUp: %w", err)
		}
		// Reaplica endereços IPv6 caso o kernel tenha reiniciado a pilha ao subir a interface pela 1ª vez
		for _, cidr := range []string{dt.InnerIPv6CIDR, dt.InnerLLv6CIDR} {
			if cidr == "" {
				continue
			}
			if ipNet, pErr := ParseCIDRNet(cidr); pErr == nil {
				_ = netlink.AddrReplace(lnk, &netlink.Addr{IPNet: ipNet})
			}
		}
		logf("interface %s (%s) UP mtu=%d ipv4=%s ipv6=%s", dt.Name, dt.Type, dt.MTU, dt.InnerIPv4CIDR, dt.InnerIPv6CIDR)
	}
	return nil
}

func reconcileWireGuard(wgClient *wgctrl.Client, dt DesiredTunnel, logf func(string, ...any)) error {
	lnk, err := netlink.LinkByName(dt.Name)
	if err != nil {
		wgLink := &netlink.GenericLink{
			LinkAttrs: netlink.LinkAttrs{
				Name: dt.Name,
				MTU:  dt.MTU,
			},
			LinkType: "wireguard",
		}
		if addErr := netlink.LinkAdd(wgLink); addErr != nil {
			return fmt.Errorf("LinkAdd wireguard: %w", addErr)
		}
		setAddrGenModeNone(dt.Name)
		lnk, err = netlink.LinkByName(dt.Name)
		if err != nil {
			return err
		}
	}

	privKey, err := wgtypes.ParseKey(dt.WGPrivateKey)
	if err != nil {
		return fmt.Errorf("invalid private key: %w", err)
	}
	peerPubKey, err := wgtypes.ParseKey(dt.WGPeerPubKey)
	if err != nil {
		return fmt.Errorf("invalid peer public key: %w", err)
	}
	var pskKey wgtypes.Key
	var pskPtr *wgtypes.Key
	if dt.WGPSK != "" {
		pskKey, err = wgtypes.ParseKey(dt.WGPSK)
		if err != nil {
			return fmt.Errorf("invalid psk: %w", err)
		}
		pskPtr = &pskKey
	}

	var wantEndpoint *net.UDPAddr
	if dt.RemoteEndpoint != "" && dt.RemotePort > 0 {
		ip := net.ParseIP(dt.RemoteEndpoint)
		if ip != nil {
			wantEndpoint = &net.UDPAddr{IP: ip, Port: dt.RemotePort}
		}
	}
	wantKA := time.Duration(dt.Keepalive) * time.Second

	needConfigure := true
	if dev, dErr := wgClient.Device(dt.Name); dErr == nil {
		portMatch := dt.LocalPort == 0 || dev.ListenPort == dt.LocalPort
		if dev.PrivateKey == privKey && portMatch && len(dev.Peers) == 1 {
			p := dev.Peers[0]
			epMatch := true
			if wantEndpoint != nil {
				epMatch = p.Endpoint != nil && p.Endpoint.IP.Equal(wantEndpoint.IP) && p.Endpoint.Port == wantEndpoint.Port
			}
			kaMatch := p.PersistentKeepaliveInterval == wantKA
			pskMatch := p.PresharedKey == pskKey
			if p.PublicKey == peerPubKey && pskMatch && epMatch && kaMatch && hasFullAllowedIPs(p.AllowedIPs) {
				needConfigure = false
			}
		}
	}

	if needConfigure {
		_, all4, _ := net.ParseCIDR("0.0.0.0/0")
		_, all6, _ := net.ParseCIDR("::/0")
		peerCfg := wgtypes.PeerConfig{
			PublicKey:                   peerPubKey,
			PresharedKey:                pskPtr,
			Endpoint:                    wantEndpoint,
			PersistentKeepaliveInterval: &wantKA,
			ReplaceAllowedIPs:           true,
			AllowedIPs:                  []net.IPNet{*all4, *all6},
		}
		cfg := wgtypes.Config{
			PrivateKey:   &privKey,
			ReplacePeers: true,
			Peers:        []wgtypes.PeerConfig{peerCfg},
		}
		if dt.LocalPort > 0 {
			lp := dt.LocalPort
			cfg.ListenPort = &lp
		}
		if err := wgClient.ConfigureDevice(dt.Name, cfg); err != nil {
			return fmt.Errorf("wgctrl.ConfigureDevice: %w", err)
		}
		logf("configured WireGuard peer on %s (listen=%d remote=%v keepalive=%s)", dt.Name, dt.LocalPort, wantEndpoint, wantKA)
	}

	return reconcileTunnelAddressesAndUp(lnk, dt, logf)
}

func hasFullAllowedIPs(allowed []net.IPNet) bool {
	has4, has6 := false, false
	for _, n := range allowed {
		ones, bits := n.Mask.Size()
		if ones == 0 && bits == 32 {
			has4 = true
		}
		if ones == 0 && bits == 128 {
			has6 = true
		}
	}
	return has4 && has6
}

func reconcileNetlinkTunnel(dt DesiredTunnel, logf func(string, ...any)) error {
	desiredLink, err := buildNetlinkDevice(dt)
	if err != nil {
		return err
	}

	cur, err := netlink.LinkByName(dt.Name)
	if err == nil && cur.Type() != desiredLink.Type() {
		_ = netlink.LinkSetDown(cur)
		_ = netlink.LinkDel(cur)
		cur = nil
	}
	if cur == nil {
		if addErr := netlink.LinkAdd(desiredLink); addErr != nil {
			return fmt.Errorf("LinkAdd %s (%s): %w", dt.Name, desiredLink.Type(), addErr)
		}
		setAddrGenModeNone(dt.Name)
		cur, err = netlink.LinkByName(dt.Name)
		if err != nil {
			return err
		}
	}

	return reconcileTunnelAddressesAndUp(cur, dt, logf)
}

func buildNetlinkDevice(dt DesiredTunnel) (netlink.Link, error) {
	localIP := net.ParseIP(dt.LocalBind)
	remoteIP := net.ParseIP(dt.RemoteEndpoint)
	if dt.Family == 4 {
		localIP = localIP.To4()
		remoteIP = remoteIP.To4()
	} else {
		localIP = localIP.To16()
		remoteIP = remoteIP.To16()
	}
	if localIP == nil || remoteIP == nil {
		return nil, fmt.Errorf("invalid local (%q) or remote (%q) IP", dt.LocalBind, dt.RemoteEndpoint)
	}

	var parentIdx int
	if dt.LocalInterface != "" {
		if pl, err := netlink.LinkByName(dt.LocalInterface); err == nil && pl.Attrs() != nil {
			parentIdx = pl.Attrs().Index
		}
	}

	pmtu := uint8(1)
	if dt.DF == "clear" {
		pmtu = 0
	}
	ttl8 := uint8(0)
	if dt.TTL > 0 && dt.TTL <= 255 {
		ttl8 = uint8(dt.TTL)
	}

	attrs := netlink.LinkAttrs{
		Name: dt.Name,
		MTU:  dt.MTU,
	}

	var greFlags uint16
	if dt.GRECSum {
		greFlags |= uint16(nl.GRE_CSUM)
	}
	if dt.GRESeq {
		greFlags |= uint16(nl.GRE_SEQ)
	}

	switch dt.Type {
	case "gre4", "gre6":
		return &netlink.Gretun{
			LinkAttrs: attrs,
			Link:      uint32(parentIdx),
			Local:     localIP,
			Remote:    remoteIP,
			IKey:      dt.GREKey,
			OKey:      dt.GREKey,
			IFlags:    greFlags,
			OFlags:    greFlags,
			Ttl:       ttl8,
			PMtuDisc:  pmtu,
		}, nil

	case "gretap4", "gretap6":
		return &netlink.Gretap{
			LinkAttrs: attrs,
			Link:      uint32(parentIdx),
			Local:     localIP,
			Remote:    remoteIP,
			IKey:      dt.GREKey,
			OKey:      dt.GREKey,
			IFlags:    greFlags,
			OFlags:    greFlags,
			Ttl:       ttl8,
			PMtuDisc:  pmtu,
		}, nil

	case "vxlan4", "vxlan6":
		return &netlink.Vxlan{
			LinkAttrs:      attrs,
			VxlanId:        dt.VNI,
			VtepDevIndex:   parentIdx,
			SrcAddr:        localIP,
			Group:          remoteIP,
			TTL:            dt.TTL,
			Learning:       dt.Learning,
			UDPCSum:        dt.UDPCSum,
			UDP6ZeroCSumTx: !dt.UDPCSum && dt.Family == 6,
			UDP6ZeroCSumRx: !dt.UDPCSum && dt.Family == 6,
			Port:           dt.RemotePort,
		}, nil

	case "ipip4":
		return &netlink.Iptun{
			LinkAttrs: attrs,
			Link:      uint32(parentIdx),
			Local:     localIP,
			Remote:    remoteIP,
			Ttl:       ttl8,
			PMtuDisc:  pmtu,
		}, nil

	case "sit4":
		proto := uint8(0)
		if dt.Mode == "ipip" {
			proto = 4
		}
		return &netlink.Sittun{
			LinkAttrs: attrs,
			Link:      uint32(parentIdx),
			Local:     localIP,
			Remote:    remoteIP,
			Ttl:       ttl8,
			PMtuDisc:  pmtu,
			Proto:     proto,
		}, nil

	case "ip6tnl":
		proto := uint8(0)
		switch dt.Mode {
		case "ipip6":
			proto = 4
		case "ip6ip6":
			proto = 41
		}
		var flags uint32
		encapLim := uint8(4)
		if dt.EncapLimit == -1 {
			flags |= 0x1 // IP6_TNL_F_IGN_ENCAP_LIMIT
			encapLim = 0
		} else if dt.EncapLimit >= 0 && dt.EncapLimit <= 255 {
			encapLim = uint8(dt.EncapLimit)
		}
		return &netlink.Ip6tnl{
			LinkAttrs:  attrs,
			Link:       uint32(parentIdx),
			Local:      localIP,
			Remote:     remoteIP,
			Ttl:        ttl8,
			Proto:      proto,
			Flags:      flags,
			EncapLimit: encapLim,
		}, nil
	}

	return nil, fmt.Errorf("unsupported netlink tunnel type %s", dt.Type)
}
