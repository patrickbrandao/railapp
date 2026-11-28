package ospf

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// ManagedHeader é a primeira linha obrigatória dos arquivos gerenciados pelo railapp-ospf (§10 item 1).
const ManagedHeader = "# Managed by railapp-ospf"

// EligibleTunnel representa um túnel p2p validado e orientado ao servidor local para sondagem e configuração OSPF.
type EligibleTunnel struct {
	Name        string // nome do manifesto (ex.: wge-001a-002a ou lan-001a-002a)
	IfaceName   string // interface no kernel/FRR (igual a Name exceto direct4/direct6 onde é a_interface/b_interface)
	TunnelUUID  string
	Type        string
	Layer       string
	Role        string // "a" ou "b"
	PeerSRVID   string
	OSPFv2      bool
	OSPFv3      bool
	NetworkType string // "point-to-point" ou "broadcast"
	ProbeFamily int    // 4 ou 6
	LocalIP     string // IP interno puro sem máscara (com %iface apenas se link-local IPv6)
	RemoteIP    string // IP interno remoto puro sem máscara
}

// FRRInterfaceConfig representa a configuração consolidada por interface de rede renderizada no frr.conf.
type FRRInterfaceConfig struct {
	IfaceName   string
	OSPFv2      bool
	OSPFv3      bool
	NetworkType string // "point-to-point" ou "broadcast"
	Cost        uint16
}

// SelectEligibleTunnels filtra e orienta os túneis aptos para OSPF no servidor local (§6.1 e §6.2).
// Se existingIfaces != nil, exige que IfaceName exista no mapa de interfaces presentes no kernel.
func SelectEligibleTunnels(
	cfg Config,
	localSrv servers.Server,
	allServers map[string]servers.Server,
	localVLinks map[string]vlinks.VLink,
	allTunnels map[string]tunnels.Tunnel,
	ps PolicySet,
	existingIfaces map[string]bool,
) []EligibleTunnel {
	if cfg.Status != "on" || !servers.IsEligible(localSrv, allServers) {
		return nil
	}
	if !cfg.OSPFv2 && !cfg.OSPFv3 {
		return nil
	}

	var localVLArg map[string]vlinks.VLink
	if len(localVLinks) > 0 {
		localVLArg = localVLinks
	}
	crossIssues := tunnels.ValidateLocalTunnels(localSrv.SRVID, allTunnels, localVLArg)
	badCross := make(map[string]bool, len(crossIssues))
	for _, iss := range crossIssues {
		badCross[iss.Tunnel] = true
	}

	var names []string
	for n := range allTunnels {
		names = append(names, n)
	}
	sort.Strings(names)

	// Conta registros direct* ativos por interface física local para decidir point-to-point vs broadcast (§6.2 item 2).
	directCountByIface := make(map[string]int)
	var rawCandidates []struct {
		tun       tunnels.Tunnel
		role      string
		ifaceName string
	}

	for _, name := range names {
		t := allTunnels[name]
		if t.Kind != "p2p" || t.Status != "on" {
			continue
		}
		role := tunnels.LocalRole(t, localSrv.SRVID)
		if role != "a" && role != "b" {
			continue
		}
		if ok, _ := tunnels.IsEligible(t); !ok {
			continue
		}
		if badCross[name] {
			continue
		}
		if (t.Type == "direct4" || t.Type == "direct6") && ps.SuppressedDirect[name] != "" {
			continue
		}

		v2 := cfg.OSPFv2 && t.OSPFv2
		v3 := cfg.OSPFv3 && t.OSPFv3
		if !v2 && !v3 {
			continue
		}

		iface := t.Name
		if t.Type == "direct4" || t.Type == "direct6" {
			if role == "a" {
				iface = t.AInterface
			} else {
				iface = t.BInterface
			}
		}
		if iface == "" {
			continue
		}
		if existingIfaces != nil && !existingIfaces[iface] {
			continue
		}

		if t.Type == "direct4" || t.Type == "direct6" {
			directCountByIface[iface]++
		}
		rawCandidates = append(rawCandidates, struct {
			tun       tunnels.Tunnel
			role      string
			ifaceName string
		}{tun: t, role: role, ifaceName: iface})
	}

	out := make([]EligibleTunnel, 0, len(rawCandidates))
	for _, c := range rawCandidates {
		t := c.tun
		netType := "point-to-point"
		if (t.Type == "direct4" || t.Type == "direct6") && directCountByIface[c.ifaceName] > 1 {
			netType = "broadcast"
		}
		peer := t.BSRVID
		if c.role == "b" {
			peer = t.ASRVID
		}
		fam, localIP, remoteIP, ok := resolveProbeEndpoints(t, c.role, c.ifaceName)
		if !ok {
			continue
		}
		out = append(out, EligibleTunnel{
			Name:        t.Name,
			IfaceName:   c.ifaceName,
			TunnelUUID:  t.UUID,
			Type:        t.Type,
			Layer:       t.Layer,
			Role:        c.role,
			PeerSRVID:   peer,
			OSPFv2:      cfg.OSPFv2 && t.OSPFv2,
			OSPFv3:      cfg.OSPFv3 && t.OSPFv3,
			NetworkType: netType,
			ProbeFamily: fam,
			LocalIP:     localIP,
			RemoteIP:    remoteIP,
		})
	}
	return out
}

func stripCIDRIP(cidr string) (netip.Addr, bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || !p.IsValid() {
		return netip.Addr{}, false
	}
	return p.Addr(), true
}

// resolveProbeEndpoints escolhe o par de IPs internos da sonda (§4.2 item 3):
// prefere IPv4 interno quando presente; senão IPv6 ULA interno; senão IPv6 link-local com %iface.
func resolveProbeEndpoints(t tunnels.Tunnel, role, iface string) (family int, localIP, remoteIP string, ok bool) {
	if t.AIPv4 != "" && t.BIPv4 != "" {
		a, okA := stripCIDRIP(t.AIPv4)
		b, okB := stripCIDRIP(t.BIPv4)
		if okA && okB {
			if role == "a" {
				return 4, a.String(), b.String(), true
			}
			return 4, b.String(), a.String(), true
		}
	}
	if t.AIPv6 != "" && t.BIPv6 != "" {
		a, okA := stripCIDRIP(t.AIPv6)
		b, okB := stripCIDRIP(t.BIPv6)
		if okA && okB {
			if role == "a" {
				return 6, a.String(), b.String(), true
			}
			return 6, b.String(), a.String(), true
		}
	}
	if t.ALLv6 != "" && t.BLLv6 != "" {
		a, okA := stripCIDRIP(t.ALLv6)
		b, okB := stripCIDRIP(t.BLLv6)
		if okA && okB {
			if role == "a" {
				return 6, a.String() + "%" + iface, b.String() + "%" + iface, true
			}
			return 6, b.String() + "%" + iface, a.String() + "%" + iface, true
		}
	}
	return 0, "", "", false
}

// BuildFRRInterfaces consolida túneis elegíveis por interface do kernel, aplicando o menor custo medido
// quando múltiplos enlaces diretos compartilham a mesma interface LAN (§6.2 item 2).
func BuildFRRInterfaces(cfg Config, eligible []EligibleTunnel, costByTunnel map[string]uint16) []FRRInterfaceConfig {
	byIface := make(map[string]*FRRInterfaceConfig)
	var order []string

	for _, et := range eligible {
		cost := MaxMetricCost
		if c, ok := costByTunnel[et.Name]; ok && c >= MinOperationalCost {
			cost = c
		}
		if cfg.Overload {
			cost = MaxMetricCost
		}

		cur, exists := byIface[et.IfaceName]
		if !exists {
			ic := &FRRInterfaceConfig{
				IfaceName:   et.IfaceName,
				OSPFv2:      et.OSPFv2,
				OSPFv3:      et.OSPFv3,
				NetworkType: et.NetworkType,
				Cost:        cost,
			}
			byIface[et.IfaceName] = ic
			order = append(order, et.IfaceName)
			continue
		}
		if et.OSPFv2 {
			cur.OSPFv2 = true
		}
		if et.OSPFv3 {
			cur.OSPFv3 = true
		}
		if et.NetworkType == "broadcast" {
			cur.NetworkType = "broadcast"
		}
		if cost < cur.Cost {
			cur.Cost = cost
		}
	}

	sort.Strings(order)
	out := make([]FRRInterfaceConfig, 0, len(order))
	for _, ifn := range order {
		out = append(out, *byIface[ifn])
	}
	return out
}

// RenderFRRDaemons gera deterministicamente o conteúdo de /etc/frr/daemons (§10 item 1).
func RenderFRRDaemons() string {
	var b strings.Builder
	b.WriteString(ManagedHeader + "\n")
	b.WriteString("zebra=yes\n")
	b.WriteString("bgpd=no\n")
	b.WriteString("ospfd=yes\n")
	b.WriteString("ospf6d=yes\n")
	b.WriteString("ripd=no\n")
	b.WriteString("ripngd=no\n")
	b.WriteString("isisd=no\n")
	b.WriteString("pimd=no\n")
	b.WriteString("pim6d=no\n")
	b.WriteString("ldpd=no\n")
	b.WriteString("nhrpd=no\n")
	b.WriteString("eigrpd=no\n")
	b.WriteString("babeld=no\n")
	b.WriteString("sharpd=no\n")
	b.WriteString("pbrd=no\n")
	b.WriteString("bfdd=yes\n")
	b.WriteString("fabricd=no\n")
	b.WriteString("vrrpd=no\n")
	b.WriteString("pathd=no\n")
	b.WriteString("\n")
	b.WriteString("vtysh_enable=yes\n")
	b.WriteString("zebra_options=\"  -A 127.0.0.1 -s 90000000\"\n")
	b.WriteString("ospfd_options=\"  -A 127.0.0.1\"\n")
	b.WriteString("ospf6d_options=\" -A ::1\"\n")
	b.WriteString("bfdd_options=\"   -A 127.0.0.1\"\n")
	return b.String()
}

// RenderFRRConf renderiza deterministicamente /etc/frr/frr.conf conforme specs/ospf.md §10.
func RenderFRRConf(
	cfg Config,
	localSrv servers.Server,
	ps PolicySet,
	ifaces []FRRInterfaceConfig,
) string {
	var b strings.Builder
	b.WriteString(ManagedHeader + "\n")
	b.WriteString("frr defaults traditional\n")
	hostname := localSrv.Hostname
	if hostname == "" {
		hostname = localSrv.Name
	}
	if hostname == "" {
		hostname = "railapp-" + localSrv.SRVID
	}
	fmt.Fprintf(&b, "hostname %s\n", hostname)
	b.WriteString("service integrated-vtysh-config\n")
	b.WriteString("!\n")

	if cfg.Status != "on" || localSrv.Lo4 == "" {
		return b.String()
	}

	if cfg.BFD {
		b.WriteString("bfd\n")
		b.WriteString(" profile railapp-fast\n")
		fmt.Fprintf(&b, "  detect-multiplier %d\n", cfg.BFDMult)
		fmt.Fprintf(&b, "  transmit-interval %d\n", cfg.BFDTxMS)
		fmt.Fprintf(&b, "  receive-interval %d\n", cfg.BFDRxMS)
		b.WriteString("  no echo-mode\n")
		b.WriteString(" exit\n")
		b.WriteString("exit\n")
		b.WriteString("!\n")
	}

	// --- Política IPv4 ---
	b.WriteString("! --- BARREIRA DE BLOQUEIO DE UNDERLAY (IPv4) ---\n")
	for i, r := range ps.ForbiddenV4 {
		fmt.Fprintf(&b, "ip prefix-list RAILAPP_FORBIDDEN_V4 seq %d permit %s\n", (i+1)*10, r.String())
	}
	b.WriteString("!\n")
	b.WriteString("! --- ALLOWLIST DE EXPORTACAO E FIB (IPv4) ---\n")
	fmt.Fprintf(&b, "ip prefix-list RAILAPP_EXPORT_V4 seq 10 permit %s/32\n", localSrv.Lo4)
	b.WriteString("ip prefix-list RAILAPP_EXPORT_V4 seq 20 permit 10.128.0.0/9 le 32\n")
	b.WriteString("!\n")
	b.WriteString("ip prefix-list RAILAPP_FIB_ALLOW_V4 seq 10 permit 169.254.0.0/16 le 32\n")
	b.WriteString("ip prefix-list RAILAPP_FIB_ALLOW_V4 seq 20 permit 10.128.0.0/9 le 32\n")
	for i, r := range ps.AuthorizedDirectV4 {
		fmt.Fprintf(&b, "ip prefix-list RAILAPP_FIB_ALLOW_V4 seq %d permit %s\n", 30+i*10, r.String())
	}
	b.WriteString("!\n")

	if len(ps.ForbiddenV4) > 0 {
		b.WriteString("route-map RAILAPP_OSPF4_EXPORT deny 10\n")
		b.WriteString(" match ip address prefix-list RAILAPP_FORBIDDEN_V4\n")
		b.WriteString("exit\n")
	}
	b.WriteString("route-map RAILAPP_OSPF4_EXPORT permit 20\n")
	b.WriteString(" match ip address prefix-list RAILAPP_EXPORT_V4\n")
	b.WriteString(" set metric 1\n")
	b.WriteString(" set metric-type type-1\n")
	b.WriteString("exit\n")
	b.WriteString("route-map RAILAPP_OSPF4_EXPORT deny 999\n")
	b.WriteString("exit\n")
	b.WriteString("!\n")

	if len(ps.ForbiddenV4) > 0 {
		b.WriteString("route-map RAILAPP_ZEBRA_OSPF4_IN deny 10\n")
		b.WriteString(" match ip address prefix-list RAILAPP_FORBIDDEN_V4\n")
		b.WriteString("exit\n")
	}
	b.WriteString("route-map RAILAPP_ZEBRA_OSPF4_IN permit 20\n")
	b.WriteString(" match ip address prefix-list RAILAPP_FIB_ALLOW_V4\n")
	b.WriteString("exit\n")
	b.WriteString("route-map RAILAPP_ZEBRA_OSPF4_IN deny 999\n")
	b.WriteString("exit\n")
	b.WriteString("!\n")

	// --- Política IPv6 ---
	b.WriteString("! --- BARREIRA DE BLOQUEIO DE UNDERLAY E ALLOWLIST (IPv6) ---\n")
	for i, r := range ps.ForbiddenV6 {
		fmt.Fprintf(&b, "ipv6 prefix-list RAILAPP_FORBIDDEN_V6 seq %d permit %s\n", (i+1)*10, r.String())
	}
	if len(ps.ForbiddenV6) > 0 {
		b.WriteString("!\n")
	}
	if localSrv.Lo6 != "" {
		fmt.Fprintf(&b, "ipv6 prefix-list RAILAPP_EXPORT_V6 seq 10 permit %s/128\n", localSrv.Lo6)
		b.WriteString("!\n")
	}
	b.WriteString("ipv6 prefix-list RAILAPP_FIB_ALLOW_V6 seq 10 permit fd00:169:254::/48 le 128\n")
	for i, r := range ps.AuthorizedDirectV6 {
		fmt.Fprintf(&b, "ipv6 prefix-list RAILAPP_FIB_ALLOW_V6 seq %d permit %s\n", 20+i*10, r.String())
	}
	b.WriteString("!\n")

	if len(ps.ForbiddenV6) > 0 {
		b.WriteString("route-map RAILAPP_OSPF6_EXPORT deny 10\n")
		b.WriteString(" match ipv6 address prefix-list RAILAPP_FORBIDDEN_V6\n")
		b.WriteString("exit\n")
	}
	if localSrv.Lo6 != "" {
		b.WriteString("route-map RAILAPP_OSPF6_EXPORT permit 20\n")
		b.WriteString(" match ipv6 address prefix-list RAILAPP_EXPORT_V6\n")
		b.WriteString(" set metric 1\n")
		b.WriteString(" set metric-type type-1\n")
		b.WriteString("exit\n")
	}
	b.WriteString("route-map RAILAPP_OSPF6_EXPORT deny 999\n")
	b.WriteString("exit\n")
	b.WriteString("!\n")

	if len(ps.ForbiddenV6) > 0 {
		b.WriteString("route-map RAILAPP_ZEBRA_OSPF6_IN deny 10\n")
		b.WriteString(" match ipv6 address prefix-list RAILAPP_FORBIDDEN_V6\n")
		b.WriteString("exit\n")
	}
	b.WriteString("route-map RAILAPP_ZEBRA_OSPF6_IN permit 20\n")
	b.WriteString(" match ipv6 address prefix-list RAILAPP_FIB_ALLOW_V6\n")
	b.WriteString("exit\n")
	b.WriteString("route-map RAILAPP_ZEBRA_OSPF6_IN deny 999\n")
	b.WriteString("exit\n")
	b.WriteString("!\n")

	// --- Filtro Zebra -> Kernel FIB ---
	b.WriteString("! --- FILTRO ZEBRA -> KERNEL FIB ---\n")
	b.WriteString("ip protocol ospf route-map RAILAPP_ZEBRA_OSPF4_IN\n")
	b.WriteString("ipv6 protocol ospf6 route-map RAILAPP_ZEBRA_OSPF6_IN\n")
	b.WriteString("!\n")

	// --- Interfaces OSPF (lo entra APENAS com ip ospf area 0.0.0.0 <lo4> por endereço exato; NUNCA em ospf6 — §7.1 item 2) ---
	b.WriteString("! --- INTERFACES DE TUNEL OSPF ---\n")
	if cfg.OSPFv2 && localSrv.Lo4 != "" {
		b.WriteString("interface lo\n")
		fmt.Fprintf(&b, " ip ospf area 0.0.0.0 %s\n", localSrv.Lo4)
		b.WriteString("exit\n")
	}
	for _, ic := range ifaces {
		if ic.IfaceName == "lo" {
			continue
		}
		cost := ic.Cost
		if cost < MinOperationalCost {
			cost = MaxMetricCost
		}
		if cfg.Overload {
			cost = MaxMetricCost
		}
		fmt.Fprintf(&b, "interface %s\n", ic.IfaceName)
		if cfg.OSPFv2 && ic.OSPFv2 {
			b.WriteString(" ip ospf area 0.0.0.0\n")
			fmt.Fprintf(&b, " ip ospf network %s\n", ic.NetworkType)
			fmt.Fprintf(&b, " ip ospf hello-interval %d\n", cfg.HelloInterval)
			fmt.Fprintf(&b, " ip ospf dead-interval %d\n", cfg.DeadInterval)
			fmt.Fprintf(&b, " ip ospf cost %d\n", cost)
			if cfg.BFD {
				b.WriteString(" ip ospf bfd\n")
				b.WriteString(" ip ospf bfd profile railapp-fast\n")
			}
		}
		if cfg.OSPFv3 && ic.OSPFv3 {
			b.WriteString(" ipv6 ospf6 area 0.0.0.0\n")
			fmt.Fprintf(&b, " ipv6 ospf6 network %s\n", ic.NetworkType)
			fmt.Fprintf(&b, " ipv6 ospf6 hello-interval %d\n", cfg.HelloInterval)
			fmt.Fprintf(&b, " ipv6 ospf6 dead-interval %d\n", cfg.DeadInterval)
			fmt.Fprintf(&b, " ipv6 ospf6 cost %d\n", cost)
			if cfg.BFD {
				b.WriteString(" ipv6 ospf6 bfd profile railapp-fast\n")
			}
		}
		b.WriteString("exit\n")
	}
	b.WriteString("!\n")

	// --- Instâncias OSPF ---
	b.WriteString("! --- INSTANCIAS OSPF ---\n")
	if cfg.OSPFv2 {
		b.WriteString("router ospf\n")
		fmt.Fprintf(&b, " ospf router-id %s\n", localSrv.Lo4)
		b.WriteString(" passive-interface default\n")
		for _, ic := range ifaces {
			if ic.IfaceName != "lo" && ic.OSPFv2 {
				fmt.Fprintf(&b, " no passive-interface %s\n", ic.IfaceName)
			}
		}
		b.WriteString(" max-metric router-lsa on-startup 15\n")
		if cfg.Overload {
			b.WriteString(" max-metric router-lsa administrative\n")
		}
		b.WriteString(" redistribute connected metric-type 1 metric 1 route-map RAILAPP_OSPF4_EXPORT\n")
		b.WriteString("exit\n")
		b.WriteString("!\n")
	}
	if cfg.OSPFv3 {
		b.WriteString("router ospf6\n")
		fmt.Fprintf(&b, " ospf6 router-id %s\n", localSrv.Lo4)
		b.WriteString(" redistribute connected route-map RAILAPP_OSPF6_EXPORT\n")
		b.WriteString("exit\n")
		b.WriteString("!\n")
	}

	return b.String()
}
