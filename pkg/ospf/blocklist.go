package ospf

import (
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// PrefixRule representa uma entrada determinística em prefix-list do FRR:
// quando Le == 0, corresponde exatamente a Prefix; quando Le > 0 (ex.: 32 ou 128), corresponde a Prefix com "le <Le>".
type PrefixRule struct {
	Prefix netip.Prefix
	Le     int
}

// String formata a cláusula "A.B.C.D/M" ou "A.B.C.D/M le 32" (RFC 5952 para IPv6).
func (r PrefixRule) String() string {
	if r.Le > r.Prefix.Bits() {
		return fmt.Sprintf("%s le %d", r.Prefix.String(), r.Le)
	}
	return r.Prefix.String()
}

// Matches informa se um prefixo candidato (ex.: rota instalada na FIB) é coberto por esta regra de prefix-list.
func (r PrefixRule) Matches(cand netip.Prefix) bool {
	cand = cand.Masked()
	if cand.Addr().Is4() != r.Prefix.Addr().Is4() {
		return false
	}
	if !r.Prefix.Contains(cand.Addr()) {
		return false
	}
	if r.Le == 0 {
		return cand.Bits() == r.Prefix.Bits()
	}
	return cand.Bits() >= r.Prefix.Bits() && cand.Bits() <= r.Le
}

// DNSResolver resolve um FQDN em endereços A/AAAA conhecidos localmente.
type DNSResolver func(host string) []netip.Addr

// PolicySet consolida a Underlay Blocklist (FORBIDDEN_V4/V6), sub-redes direct4/6 autorizadas
// e túneis direct4/6 suprimidos pela regra de exclusão mútua (§7.2.2 e §7.2.3).
type PolicySet struct {
	ForbiddenV4        []PrefixRule
	ForbiddenV6        []PrefixRule
	AuthorizedDirectV4 []PrefixRule
	AuthorizedDirectV6 []PrefixRule
	SuppressedDirect   map[string]string // tunnelName -> motivo
}

// IsForbiddenPrefix verifica se pfx bate em qualquer entrada de FORBIDDEN_V4 ou FORBIDDEN_V6.
func (ps PolicySet) IsForbiddenPrefix(pfx netip.Prefix) bool {
	pfx = pfx.Masked()
	if pfx.Addr().Is4() {
		for _, r := range ps.ForbiddenV4 {
			if r.Matches(pfx) {
				return true
			}
		}
		return false
	}
	for _, r := range ps.ForbiddenV6 {
		if r.Matches(pfx) {
			return true
		}
	}
	return false
}

// BuildPolicySet constrói deterministicamente FORBIDDEN_V4 e FORBIDDEN_V6 a partir de:
// 1. Todos os vlinks locais (inclusive status=="off");
// 2. server.ini e todos os servers/*.ini (literais IPv4/IPv6 + FQDNs resolvidos);
// 3. Todos os tunnels/*.ini (sub-redes a_local/b_local e hosts bind/endpoint/gateway),
// aplicando a regra de exclusão mútua de direct4/direct6 (specs/ospf.md §7.2.2 e §7.2.3).
func BuildPolicySet(
	localSrv servers.Server,
	allServers map[string]servers.Server,
	localVLinks map[string]vlinks.VLink,
	allTunnels map[string]tunnels.Tunnel,
	resolveDNS DNSResolver,
	warnf func(format string, args ...any),
) PolicySet {
	ps := PolicySet{
		SuppressedDirect: make(map[string]string),
	}

	// 1. Identifica todos os vlinks/interfaces que sustentam qualquer túnel encapsulado ativo (layer != "native", status == "on").
	encapUUIDs := make(map[string]string)      // vlink_uuid -> encapTunnelName
	encapSrvVLinks := make(map[string]string)  // "srvid|vlink" -> encapTunnelName
	encapSrvIfaces := make(map[string]string)  // "srvid|iface" -> encapTunnelName
	encapLocalIfaces := make(map[string]string) // local iface -> encapTunnelName
	encapMemberSlots := make(map[string]string) // "srvid+slot" -> mcastTunnelName

	var tunNames []string
	for n := range allTunnels {
		tunNames = append(tunNames, n)
	}
	sort.Strings(tunNames)

	for _, name := range tunNames {
		t := allTunnels[name]
		if t.Status != "on" || t.Layer == "native" {
			continue
		}
		if t.Kind == "p2p" {
			if t.AVLinkUUID != "" {
				encapUUIDs[t.AVLinkUUID] = name
			}
			if t.BVLinkUUID != "" {
				encapUUIDs[t.BVLinkUUID] = name
			}
			if t.ASRVID != "" && t.AVLink != "" {
				encapSrvVLinks[t.ASRVID+"|"+t.AVLink] = name
			}
			if t.BSRVID != "" && t.BVLink != "" {
				encapSrvVLinks[t.BSRVID+"|"+t.BVLink] = name
			}
			if t.ASRVID != "" && t.AInterface != "" {
				encapSrvIfaces[t.ASRVID+"|"+t.AInterface] = name
				if t.ASRVID == localSrv.SRVID {
					encapLocalIfaces[t.AInterface] = name
				}
			}
			if t.BSRVID != "" && t.BInterface != "" {
				encapSrvIfaces[t.BSRVID+"|"+t.BInterface] = name
				if t.BSRVID == localSrv.SRVID {
					encapLocalIfaces[t.BInterface] = name
				}
			}
		} else if t.Kind == "mcast" {
			if mem, ok := t.Params["members"].(string); ok {
				for _, tok := range strings.Split(mem, ",") {
					tok = strings.TrimSpace(tok)
					if tok != "" {
						encapMemberSlots[tok] = name
					}
				}
			}
		}
	}

	slots4, slots6 := vlinks.ComputeSlots(localVLinks)

	// 2. Avalia quais enlaces direct4/direct6 estão autorizados vs suprimidos (§7.2.3).
	exemptLocalVLinkUUID := make(map[string]bool)
	exemptLocalVLinkName := make(map[string]bool)
	var authDirect4, authDirect6 []PrefixRule

	for _, name := range tunNames {
		t := allTunnels[name]
		if t.Type != "direct4" && t.Type != "direct6" {
			continue
		}
		if t.Status != "on" {
			continue
		}
		if ok, _ := tunnels.IsEligible(t); !ok {
			continue
		}
		conflictBy := ""
		if t.AVLinkUUID != "" && encapUUIDs[t.AVLinkUUID] != "" {
			conflictBy = encapUUIDs[t.AVLinkUUID]
		} else if t.BVLinkUUID != "" && encapUUIDs[t.BVLinkUUID] != "" {
			conflictBy = encapUUIDs[t.BVLinkUUID]
		} else if t.AVLink != "" && encapSrvVLinks[t.ASRVID+"|"+t.AVLink] != "" {
			conflictBy = encapSrvVLinks[t.ASRVID+"|"+t.AVLink]
		} else if t.BVLink != "" && encapSrvVLinks[t.BSRVID+"|"+t.BVLink] != "" {
			conflictBy = encapSrvVLinks[t.BSRVID+"|"+t.BVLink]
		} else if t.AInterface != "" && encapSrvIfaces[t.ASRVID+"|"+t.AInterface] != "" {
			conflictBy = encapSrvIfaces[t.ASRVID+"|"+t.AInterface]
		} else if t.BInterface != "" && encapSrvIfaces[t.BSRVID+"|"+t.BInterface] != "" {
			conflictBy = encapSrvIfaces[t.BSRVID+"|"+t.BInterface]
		} else if encapMemberSlots[t.ASRVID+t.ASlot] != "" {
			conflictBy = encapMemberSlots[t.ASRVID+t.ASlot]
		} else if encapMemberSlots[t.BSRVID+t.BSlot] != "" {
			conflictBy = encapMemberSlots[t.BSRVID+t.BSlot]
		}

		if conflictBy != "" {
			reason := fmt.Sprintf("underlay vlink/interface also anchors active encapsulated tunnel %s", conflictBy)
			ps.SuppressedDirect[name] = reason
			if warnf != nil {
				warnf("suppressing OSPF on %s (%s): %s", name, t.Type, reason)
			}
			continue
		}

		// Enlace direct* autorizado! Isenta a sub-rede local (<net>/<plen>) de FORBIDDEN e inclui em FIB_ALLOW.
		if t.ASRVID == localSrv.SRVID {
			if t.AVLinkUUID != "" {
				exemptLocalVLinkUUID[t.AVLinkUUID] = true
			}
			if t.AVLink != "" {
				exemptLocalVLinkName[t.AVLink] = true
			}
		} else if t.BSRVID == localSrv.SRVID {
			if t.BVLinkUUID != "" {
				exemptLocalVLinkUUID[t.BVLinkUUID] = true
			}
			if t.BVLink != "" {
				exemptLocalVLinkName[t.BVLink] = true
			}
		}

		for _, cidr := range []string{t.ALocal, t.BLocal} {
			if pfx, err := netip.ParsePrefix(strings.TrimSpace(cidr)); err == nil && pfx.IsValid() {
				netPfx := pfx.Masked()
				if netPfx.Addr().Is4() {
					le := 0
					if netPfx.Bits() < 32 {
						le = 32
					}
					authDirect4 = append(authDirect4, PrefixRule{Prefix: netPfx, Le: le})
				} else if netPfx.Addr().Is6() && !netPfx.Addr().Is4In6() {
					le := 0
					if netPfx.Bits() < 128 {
						le = 128
					}
					authDirect6 = append(authDirect6, PrefixRule{Prefix: netPfx, Le: le})
				}
			}
		}
	}

	var v4Rules, v6Rules []PrefixRule

	addHostAddr := func(addr netip.Addr) {
		if !addr.IsValid() {
			return
		}
		if addr.Is4In6() {
			addr = netip.AddrFrom4(addr.As4())
		}
		addr = addr.WithZone("")
		if addr.Is4() {
			v4Rules = append(v4Rules, PrefixRule{Prefix: netip.PrefixFrom(addr, 32), Le: 0})
		} else if addr.Is6() {
			v6Rules = append(v6Rules, PrefixRule{Prefix: netip.PrefixFrom(addr, 128), Le: 0})
		}
	}

	addPureIPStr := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if addr, err := netip.ParseAddr(s); err == nil {
			addHostAddr(addr)
		}
	}

	addLocalCIDR := func(cidr string, includeSubnet bool) {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			return
		}
		pfx, err := netip.ParsePrefix(cidr)
		if err != nil || !pfx.IsValid() || pfx.Addr().Is4In6() {
			return
		}
		if includeSubnet {
			netPfx := pfx.Masked()
			if netPfx.Addr().Is4() {
				le := 0
				if netPfx.Bits() < 32 {
					le = 32
				}
				v4Rules = append(v4Rules, PrefixRule{Prefix: netPfx, Le: le})
			} else {
				le := 0
				if netPfx.Bits() < 128 {
					le = 128
				}
				v6Rules = append(v6Rules, PrefixRule{Prefix: netPfx, Le: le})
			}
		}
		addHostAddr(pfx.Addr())
	}

	// Fonte 1: todos os /etc/railapp/vlinks/*.ini locais (inclusive status=="off")
	var vlNames []string
	for n := range localVLinks {
		vlNames = append(vlNames, n)
	}
	sort.Strings(vlNames)
	for _, n := range vlNames {
		vl := localVLinks[n]
		isLan := vl.Type == "lan4" || vl.Type == "lan6"
		slot := slots4[vl.Name]
		if vlinks.Family(vl.Type) == 6 {
			slot = slots6[vl.Name]
		}
		usedByEncap := (vl.UUID != "" && encapUUIDs[vl.UUID] != "") ||
			(localSrv.SRVID != "" && encapSrvVLinks[localSrv.SRVID+"|"+vl.Name] != "") ||
			(vl.Interface != "" && encapLocalIfaces[vl.Interface] != "") ||
			(localSrv.SRVID != "" && slot != "" && encapMemberSlots[localSrv.SRVID+slot] != "")

		isExemptDirect := isLan && !usedByEncap && (exemptLocalVLinkUUID[vl.UUID] || exemptLocalVLinkName[vl.Name])
		addLocalCIDR(vl.Local, !isExemptDirect)
		addPureIPStr(vl.Bind)
		addPureIPStr(vl.Endpoint)
		addPureIPStr(vl.Gateway)
	}

	// Fonte 2: server.ini local + todos os servers/*.ini (literais + DNS resolvido)
	addServerAddresses := func(srv servers.Server) {
		if strings.TrimSpace(srv.Address) == "" {
			return
		}
		for _, item := range strings.Split(srv.Address, ",") {
			tok := strings.TrimSpace(item)
			if tok == "" {
				continue
			}
			host := tok
			if strings.HasPrefix(tok, "[") {
				if h, _, err := net.SplitHostPort(tok); err == nil {
					host = h
				} else if strings.HasSuffix(tok, "]") {
					host = tok[1 : len(tok)-1]
				}
			} else if strings.Count(tok, ":") == 1 {
				if h, _, err := net.SplitHostPort(tok); err == nil {
					host = h
				}
			}
			if addr, err := netip.ParseAddr(host); err == nil {
				addHostAddr(addr)
				continue
			}
			if resolveDNS != nil {
				for _, resolved := range resolveDNS(strings.ToLower(strings.TrimSuffix(host, "."))) {
					addHostAddr(resolved)
				}
			}
		}
	}

	addServerAddresses(localSrv)
	var srvIDs []string
	for k := range allServers {
		srvIDs = append(srvIDs, k)
	}
	sort.Strings(srvIDs)
	for _, k := range srvIDs {
		addServerAddresses(allServers[k])
	}

	// Fonte 3: todos os tunnels/*.ini
	for _, name := range tunNames {
		t := allTunnels[name]
		if t.Kind != "p2p" {
			continue
		}
		isAuthorizedDirect := (t.Type == "direct4" || t.Type == "direct6") && t.Status == "on" && ps.SuppressedDirect[name] == ""
		if isAuthorizedDirect {
			if ok, _ := tunnels.IsEligible(t); !ok {
				isAuthorizedDirect = false
			}
		}
		addLocalCIDR(t.ALocal, !isAuthorizedDirect)
		addLocalCIDR(t.BLocal, !isAuthorizedDirect)
		addPureIPStr(t.ABind)
		addPureIPStr(t.BBind)
		addPureIPStr(t.AEndpoint)
		addPureIPStr(t.BEndpoint)
		addPureIPStr(t.AGateway)
		addPureIPStr(t.BGateway)
	}

	ps.ForbiddenV4 = dedupAndSortRules(v4Rules)
	ps.ForbiddenV6 = dedupAndSortRules(v6Rules)
	ps.AuthorizedDirectV4 = dedupAndSortRules(authDirect4)
	ps.AuthorizedDirectV6 = dedupAndSortRules(authDirect6)
	return ps
}

func dedupAndSortRules(in []PrefixRule) []PrefixRule {
	if len(in) == 0 {
		return []PrefixRule{}
	}
	type key struct {
		pfx string
		le  int
	}
	seen := make(map[key]bool, len(in))
	out := make([]PrefixRule, 0, len(in))
	for _, r := range in {
		r.Prefix = r.Prefix.Masked()
		maxBits := 32
		if r.Prefix.Addr().Is6() {
			maxBits = 128
		}
		if r.Prefix.Bits() >= maxBits {
			r.Le = 0
		}
		k := key{pfx: r.Prefix.String(), le: r.Le}
		if !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if cmp := out[i].Prefix.Addr().Compare(out[j].Prefix.Addr()); cmp != 0 {
			return cmp < 0
		}
		if out[i].Prefix.Bits() != out[j].Prefix.Bits() {
			return out[i].Prefix.Bits() < out[j].Prefix.Bits()
		}
		return out[i].Le < out[j].Le
	})
	return out
}
