package netprov

import (
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

var mvpSupportedTypes = map[string]bool{
	"direct4":    true,
	"direct6":    true,
	"wireguard4": true,
	"wireguard6": true,
	"gre4":       true,
	"gre6":       true,
	"gretap4":    true,
	"gretap6":    true,
	"vxlan4":     true,
	"vxlan6":     true,
	"ipip4":      true,
	"sit4":       true,
	"ip6tnl":     true,
}

// IsMVPSupported informa se o tipo de túnel pertence ao provisionador Linux MVP da Fase 1.
func IsMVPSupported(ttype string) bool {
	return mvpSupportedTypes[ttype]
}

// DesiredTunnel descreve os parâmetros já orientados ao servidor local (local vs remote) para aplicação no kernel.
type DesiredTunnel struct {
	Name           string
	Type           string
	Family         int
	MTU            int
	TTL            int
	DF             string
	Keepalive      int
	LocalInterface string
	LocalBind      string
	LocalPort      int
	RemoteEndpoint string
	RemotePort     int
	InnerIPv4CIDR  string
	InnerIPv6CIDR  string
	InnerLLv6CIDR  string

	// WireGuard
	WGPrivateKey string
	WGPeerPubKey string
	WGPSK        string

	// GRE / GRETAP / VXLAN / SIT / ip6tnl
	GREKey     uint32
	GRECSum    bool
	GRESeq     bool
	VNI        int
	Learning   bool
	UDPCSum    bool
	Mode       string
	EncapLimit int
}

// DesiredState consolida o estado desejado no kernel Linux em um ciclo de reconciliação.
type DesiredState struct {
	ServerID        int
	SRVID           string
	Lo4CIDR         string // ex.: "169.254.252.1/32" ou ""
	Lo6CIDR         string // ex.: "fd00:169:254:255::1/128" ou ""
	Tunnels         []DesiredTunnel
	DeleteIfaces    []string
	NotImplemented  []string
	SkippedReasons  map[string]string
}

// IsManagedTunnelIface informa se ifName é o nome de uma interface virtual gerenciada pelo RailApp
// (todos os nomes estruturais de túnel exceto direct4/lan-* e direct6/lax-*, que não criam interface virtual).
func IsManagedTunnelIface(ifName string) bool {
	if strings.HasPrefix(ifName, "lan-") || strings.HasPrefix(ifName, "lax-") {
		return false
	}
	_, _, _, _, _, _, err := tunnels.ParseTunnelName(ifName)
	return err == nil
}

// BuildDesiredState calcula de forma pura e determinística o estado desejado do kernel.
func BuildDesiredState(
	localSrv servers.Server,
	localVLinks map[string]vlinks.VLink,
	allTunnels map[string]tunnels.Tunnel,
	existingKernelIfaces []string,
) DesiredState {
	st := DesiredState{
		ServerID:       localSrv.ID,
		SRVID:          localSrv.SRVID,
		SkippedReasons: make(map[string]string),
	}

	if localSrv.ID >= 1 && localSrv.ID <= 999 && localSrv.Status == "on" {
		lo4, lo6 := servers.ComputeLoopbacks(localSrv.ID)
		if lo4 != "" {
			st.Lo4CIDR = lo4 + "/32"
		}
		if lo6 != "" {
			st.Lo6CIDR = lo6 + "/128"
		}
	}

	wantedVirtIfaces := make(map[string]bool)

	if localSrv.ID >= 1 && localSrv.SRVID != "" && localSrv.Status == "on" {
		var names []string
		for n := range allTunnels {
			names = append(names, n)
		}
		sort.Strings(names)

		// Validação cruzada global contra vlinks locais (quando presentes)
		var localVLArg map[string]vlinks.VLink
		if len(localVLinks) > 0 {
			localVLArg = localVLinks
		}
		crossIssues := tunnels.ValidateLocalTunnels(localSrv.SRVID, allTunnels, localVLArg)
		invalidByCross := make(map[string]string)
		for _, iss := range crossIssues {
			if _, exists := invalidByCross[iss.Tunnel]; !exists {
				invalidByCross[iss.Tunnel] = iss.Reason
			}
		}

		for _, name := range names {
			t := allTunnels[name]
			role := tunnels.LocalRole(t, localSrv.SRVID)
			if role == "" {
				continue
			}
			if t.Status != "on" {
				st.SkippedReasons[name] = "status=off"
				continue
			}
			if ok, reason := tunnels.IsEligible(t); !ok {
				st.SkippedReasons[name] = reason
				continue
			}
			if reason, bad := invalidByCross[name]; bad {
				st.SkippedReasons[name] = reason
				continue
			}
			if !IsMVPSupported(t.Type) {
				st.NotImplemented = append(st.NotImplemented, fmt.Sprintf("%s (%s): not_implemented_in_v1", name, t.Type))
				st.SkippedReasons[name] = "not_implemented_in_v1"
				continue
			}

			dt := orientTunnel(t, role)
			st.Tunnels = append(st.Tunnels, dt)
			if t.Type != "direct4" && t.Type != "direct6" {
				wantedVirtIfaces[t.Name] = true
			}
		}
	}

	for _, ifName := range existingKernelIfaces {
		if IsManagedTunnelIface(ifName) && !wantedVirtIfaces[ifName] {
			st.DeleteIfaces = append(st.DeleteIfaces, ifName)
		}
	}
	sort.Strings(st.DeleteIfaces)
	return st
}

func orientTunnel(t tunnels.Tunnel, role string) DesiredTunnel {
	dt := DesiredTunnel{
		Name:      t.Name,
		Type:      t.Type,
		Family:    t.Family,
		MTU:       t.MTU,
		TTL:       t.TTL,
		DF:        t.DF,
		Keepalive: t.Keepalive,
	}

	if role == "a" {
		dt.LocalInterface = t.AInterface
		dt.LocalBind = t.ABind
		dt.LocalPort = t.APort
		dt.RemoteEndpoint = t.BEndpoint
		dt.RemotePort = t.BPort
		dt.InnerIPv4CIDR = t.AIPv4
		dt.InnerIPv6CIDR = t.AIPv6
		dt.InnerLLv6CIDR = t.ALLv6
		dt.WGPrivateKey = strParam(t.Params, "a_privkey")
		dt.WGPeerPubKey = strParam(t.Params, "b_pubkey")
	} else {
		dt.LocalInterface = t.BInterface
		dt.LocalBind = t.BBind
		dt.LocalPort = t.BPort
		dt.RemoteEndpoint = t.AEndpoint
		dt.RemotePort = t.APort
		dt.InnerIPv4CIDR = t.BIPv4
		dt.InnerIPv6CIDR = t.BIPv6
		dt.InnerLLv6CIDR = t.BLLv6
		dt.WGPrivateKey = strParam(t.Params, "b_privkey")
		dt.WGPeerPubKey = strParam(t.Params, "a_pubkey")
	}
	dt.WGPSK = strParam(t.Params, "psk")
	dt.GREKey = uint32Param(t.Params, "gre_key")
	dt.GRECSum = boolParam(t.Params, "gre_csum")
	dt.GRESeq = boolParam(t.Params, "gre_seq")
	dt.VNI = intParam(t.Params, "vni")
	dt.Learning = boolParam(t.Params, "learning")
	dt.UDPCSum = boolParam(t.Params, "udp_csum")
	dt.Mode = strParam(t.Params, "mode")
	dt.EncapLimit = intParam(t.Params, "encaplimit")
	return dt
}

func strParam(m map[string]any, k string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

func boolParam(m map[string]any, k string) bool {
	if b, ok := m[k].(bool); ok {
		return b
	}
	return false
}

func intParam(m map[string]any, k string) int {
	switch x := m[k].(type) {
	case int:
		return x
	case uint64:
		return int(x)
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return 0
}

func uint32Param(m map[string]any, k string) uint32 {
	switch x := m[k].(type) {
	case uint64:
		return uint32(x)
	case int:
		if x > 0 {
			return uint32(x)
		}
	case float64:
		if x > 0 {
			return uint32(x)
		}
	}
	return 0
}

// ParseCIDRNet converte string CIDR (ex.: 169.254.0.5/30) em *net.IPNet preservando o IP do host!
func ParseCIDRNet(cidr string) (*net.IPNet, error) {
	ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return nil, err
	}
	return &net.IPNet{
		IP:   ip,
		Mask: ipNet.Mask,
	}, nil
}
