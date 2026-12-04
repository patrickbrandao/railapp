package tunnels

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// LocalRole informa o papel do servidor local (srvid) no túnel: "a", "b", "mcast" ou "".
func LocalRole(t Tunnel, mySRVID string) string {
	if mySRVID == "" {
		return ""
	}
	if t.Kind == "p2p" {
		if t.ASRVID == mySRVID {
			return "a"
		}
		if t.BSRVID == mySRVID {
			return "b"
		}
		return ""
	}
	if t.Kind == "mcast" {
		for _, tok := range strings.Split(asString(t.Params["members"]), ",") {
			m := strings.TrimSpace(tok)
			if len(m) == 4 && m[:3] == mySRVID {
				return "mcast"
			}
		}
	}
	return ""
}

func isRoamingProtocol(ttype string) bool {
	return strings.HasPrefix(ttype, "wireguard") ||
		strings.HasPrefix(ttype, "openvpn-") ||
		strings.HasPrefix(ttype, "ipsec-natt") ||
		strings.HasPrefix(ttype, "l2tp")
}

// IsEligible avalia a elegibilidade operacional individual de t (seção 9.2).
func IsEligible(t Tunnel) (bool, string) {
	if t.Status != "on" {
		return false, "status is off"
	}
	if _, ok := ini.ParseCanonicalUUIDv7(t.UUID); !ok {
		return false, "invalid uuid"
	}

	if t.Kind == "mcast" {
		if t.MTU < 1280 || t.MTU > t.PathMTU-t.Overhead {
			return false, "invalid mtu for mcast"
		}
		if asInt(t.Params["vni"]) < 1 || asString(t.Params["mcast_group"]) == "" || asInt(t.Params["dstport"]) < 1 || asString(t.Params["bridge"]) == "" {
			return false, "incomplete mcast params"
		}
		srvSeen := make(map[string]bool)
		for _, tok := range strings.Split(asString(t.Params["members"]), ",") {
			m := strings.TrimSpace(tok)
			if len(m) == 4 {
				srvSeen[m[:3]] = true
			}
		}
		if len(srvSeen) < 2 {
			return false, "mcast requires at least 2 distinct servers"
		}
		return true, ""
	}

	// p2p
	mtuMin := 576
	if t.AIPv6 != "" || t.ALLv6 != "" || t.BIPv6 != "" || t.BLLv6 != "" || t.Type == "direct6" {
		mtuMin = 1280
	}
	if t.MTU < mtuMin || t.MTU > t.PathMTU-t.Overhead {
		return false, "mtu out of valid range"
	}
	if t.ALocal == "" || t.ABind == "" || t.BLocal == "" || t.BBind == "" {
		return false, "incomplete endpoint local/bind anchoring"
	}

	aIsNAT := t.AVLinkType == "nat4" || t.AVLinkType == "nat6"
	bIsNAT := t.BVLinkType == "nat4" || t.BVLinkType == "nat6"
	if (aIsNAT || bIsNAT) && t.Keepalive < 1 {
		return false, "nat requires keepalive >= 1"
	}

	if isRoamingProtocol(t.Type) {
		aToB := (t.ADirection == "both" || t.ADirection == "outbound") &&
			(t.BDirection == "both" || t.BDirection == "inbound") &&
			t.BEndpoint != "" && t.BPort >= 1
		bToA := (t.BDirection == "both" || t.BDirection == "outbound") &&
			(t.ADirection == "both" || t.ADirection == "inbound") &&
			t.AEndpoint != "" && t.APort >= 1
		if !aToB && !bToA {
			return false, "no viable initiation direction with listening endpoint and port"
		}
	} else {
		if aIsNAT || bIsNAT || t.ADirection != "both" || t.BDirection != "both" || t.AEndpoint == "" || t.BEndpoint == "" {
			return false, "stateless tunnel requires non-NAT endpoints with direction=both"
		}
	}

	switch t.Type {
	case "direct4":
		if t.AVLinkType != "lan4" || t.BVLinkType != "lan4" || t.AInterface == "" || t.BInterface == "" {
			return false, "direct4 requires lan4 and non-empty interfaces"
		}
	case "direct6":
		if t.AVLinkType != "lan6" || t.BVLinkType != "lan6" || t.AInterface == "" || t.BInterface == "" {
			return false, "direct6 requires lan6 and non-empty interfaces"
		}
	case "macsec":
		if (t.AVLinkType != "lan4" && t.AVLinkType != "lan6") || t.AVLinkType != t.BVLinkType ||
			t.AGateway != "" || t.BGateway != "" || t.AInterface == "" || t.BInterface == "" {
			return false, "macsec requires direct L2 lan4/lan6 without gateway"
		}
	}

	hasV4 := t.AIPv4 != "" && t.BIPv4 != ""
	hasV6 := t.AIPv6 != "" && t.BIPv6 != ""
	hasLL6 := t.ALLv6 != "" && t.BLLv6 != ""
	if !hasV4 && !hasV6 && !hasLL6 {
		return false, "missing inner IP addressing"
	}

	// Parâmetros específicos obrigatórios (seção 9.2 item 7)
	switch t.Type {
	case "vxlan4", "vxlan6", "geneve4", "geneve6":
		if asInt(t.Params["vni"]) < 1 || t.APort < 1 || t.BPort < 1 {
			return false, "vxlan/geneve requires vni>=1 and ports>=1"
		}
	case "bareudp4", "bareudp6", "fou4", "fou6", "gue4", "gue6":
		if t.APort < 1 || t.BPort < 1 {
			return false, "udp tunnel requires a_port>=1 and b_port>=1"
		}
	case "l2tp4", "l2tp6":
		if asUint64(t.Params["a_l2tp_tid"]) < 1 || asUint64(t.Params["b_l2tp_tid"]) < 1 ||
			asUint64(t.Params["a_l2tp_sid"]) < 1 || asUint64(t.Params["b_l2tp_sid"]) < 1 {
			return false, "l2tp requires session/tunnel IDs >= 1"
		}
	case "wireguard4", "wireguard6":
		aPriv := asString(t.Params["a_privkey"])
		aPub := asString(t.Params["a_pubkey"])
		bPriv := asString(t.Params["b_privkey"])
		bPub := asString(t.Params["b_pubkey"])
		if aPriv == "" || aPub == "" || bPriv == "" || bPub == "" {
			return false, "wireguard missing keys"
		}
		derA, okA := DeriveWireGuardPublicKey(aPriv)
		derB, okB := DeriveWireGuardPublicKey(bPriv)
		if !okA || !okB || derA != aPub || derB != bPub {
			return false, "wireguard pubkey does not match privkey"
		}
		if aPub == bPub {
			return false, "wireguard a_pubkey == b_pubkey"
		}
	case "esp4", "esp6", "ipsec-natt4", "ipsec-natt6":
		if asUint64(t.Params["xfrm_if_id"]) < 1 {
			return false, "ipsec requires xfrm_if_id >= 1"
		}
		if asString(t.Params["ipsec_mode"]) == "ikev2" {
			if asString(t.Params["psk"]) == "" {
				return false, "ipsec ikev2 requires psk"
			}
		} else {
			if asString(t.Params["a_spi"]) == "" || asString(t.Params["b_spi"]) == "" ||
				asString(t.Params["a_ipsec_key"]) == "" || asString(t.Params["b_ipsec_key"]) == "" {
				return false, "ipsec static requires SPIs and keys"
			}
		}
	case "openvpn-udp4", "openvpn-udp6", "openvpn-tcp4", "openvpn-tcp6":
		if asString(t.Params["a_cert"]) == "" || asString(t.Params["a_privkey"]) == "" ||
			asString(t.Params["b_cert"]) == "" || asString(t.Params["b_privkey"]) == "" {
			return false, "openvpn requires certs and privkeys"
		}
	case "macsec":
		if asString(t.Params["macsec_mode"]) == "static" {
			aMAC, bMAC := asString(t.Params["a_mac"]), asString(t.Params["b_mac"])
			if aMAC == "" || bMAC == "" || aMAC == bMAC || asString(t.Params["a_sak"]) == "" || asString(t.Params["b_sak"]) == "" {
				return false, "macsec static requires distinct MACs and SAKs"
			}
		} else {
			if asString(t.Params["macsec_ckn"]) == "" || asString(t.Params["macsec_cak"]) == "" {
				return false, "macsec mka requires CKN and CAK"
			}
		}
	}

	return true, ""
}

// ValidationIssue descreve uma violação encontrada na validação cruzada de túneis (seção 9.3).
type ValidationIssue struct {
	Tunnel string
	Reason string
}

// ValidateLocalTunnels valida os túneis locais contra /etc/railapp/vlinks/ e detecta colisões (seção 9.3).
func ValidateLocalTunnels(mySRVID string, tunnels map[string]Tunnel, localVLinks map[string]vlinks.VLink) []ValidationIssue {
	var issues []ValidationIssue
	slots4, slots6 := vlinks.ComputeSlots(localVLinks)

	byUUID := make(map[string]vlinks.VLink)
	for _, vl := range localVLinks {
		if vl.UUID != "" {
			byUUID[vl.UUID] = vl
		}
	}

	usedPortBind := make(map[string]string)   // "bind|proto|port" -> tunnelName
	usedStateless := make(map[string]string)  // "type|bind|remote" -> tunnelName
	usedXFRM := make(map[uint64]string)       // xfrm_if_id -> tunnelName
	usedTunnelID := make(map[int]string)      // tunnel_id -> tunnelName
	var usedPrefixes []struct {
		tun string
		pfx netip.Prefix
	}

	for name, t := range tunnels {
		if t.Status != "on" {
			continue
		}
		if ok, reason := IsEligible(t); !ok {
			issues = append(issues, ValidationIssue{Tunnel: name, Reason: reason})
			continue
		}
		if t.Kind == "p2p" && t.TunnelID > 0 {
			if prev, dup := usedTunnelID[t.TunnelID]; dup {
				issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("duplicate tunnel_id %d with %s", t.TunnelID, prev)})
			} else {
				usedTunnelID[t.TunnelID] = name
			}
		}
		if t.Kind == "p2p" && t.Type != "direct4" && t.Type != "direct6" {
			for _, cidr := range []string{t.AIPv4, t.AIPv6} {
				if cidr == "" {
					continue
				}
				if p, err := netip.ParsePrefix(cidr); err == nil {
					netPfx := p.Masked()
					for _, existing := range usedPrefixes {
						if existing.pfx.Overlaps(netPfx) {
							issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("inner prefix %s overlaps with %s (%s)", netPfx, existing.tun, existing.pfx)})
						}
					}
					usedPrefixes = append(usedPrefixes, struct {
						tun string
						pfx netip.Prefix
					}{name, netPfx})
				}
			}
		}

		role := LocalRole(t, mySRVID)
		if role == "" {
			continue
		}

		if localVLinks != nil && (role == "a" || role == "b") {
			wantUUID := t.AVLinkUUID
			wantName := t.AVLink
			wantSlot := t.ASlot
			wantPort := t.APort
			wantDir := t.ADirection
			if role == "b" {
				wantUUID = t.BVLinkUUID
				wantName = t.BVLink
				wantSlot = t.BSlot
				wantPort = t.BPort
				wantDir = t.BDirection
			}

			var vl vlinks.VLink
			var found bool
			if wantUUID != "" {
				vl, found = byUUID[wantUUID]
			} else if wantName != "" {
				vl, found = localVLinks[wantName]
			}
			if !found {
				issues = append(issues, ValidationIssue{Tunnel: name, Reason: "referenced local vlink not found"})
			} else {
				if !vlinks.IsEligible(vl) {
					issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("local vlink %s is not eligible", vl.Name)})
				}
				if vl.Network != t.Network {
					issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("vlink network %q != tunnel network %q", vl.Network, t.Network)})
				}
				slotMap := slots4
				if t.Family == 6 {
					slotMap = slots6
				}
				if slotMap[vl.Name] != wantSlot {
					issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("vlink %s slot %q != tunnel slot %q", vl.Name, slotMap[vl.Name], wantSlot)})
				}
				if t.Type != "direct4" && t.Type != "direct6" {
					allowed := vlinks.ExpandProtocols(vl)
					if !allowed[t.Type] {
						issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("protocol %s not allowed by vlink %s", t.Type, vl.Name)})
					}
				}
				spec := typeByName[t.Type]
				if wantPort > 0 && spec.UsesPorts != "" {
					if wantDir == "both" || wantDir == "inbound" {
						expr := vl.UDPDPorts
						if spec.UsesPorts == "tcp" {
							expr = vl.TCPDPorts
						}
						if !vlinks.PortAllowed(expr, wantPort) {
							issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("port %d not allowed by vlink dports %q", wantPort, expr)})
						}
					} else if wantDir == "outbound" {
						expr := vl.UDPSPorts
						if spec.UsesPorts == "tcp" {
							expr = vl.TCPSPorts
						}
						if !vlinks.PortAllowed(expr, wantPort) {
							issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("port %d not allowed by vlink sports %q", wantPort, expr)})
						}
					}
				}
			}
		}

		// Prevenção de colisões locais no servidor
		if role == "a" || role == "b" {
			localBind := t.ABind
			localPort := t.APort
			remoteEP := t.BEndpoint
			if role == "b" {
				localBind = t.BBind
				localPort = t.BPort
				remoteEP = t.AEndpoint
			}
			spec := typeByName[t.Type]
			sharedPortDriver := strings.HasPrefix(t.Type, "vxlan") || strings.HasPrefix(t.Type, "geneve") ||
				strings.HasPrefix(t.Type, "bareudp") || strings.HasPrefix(t.Type, "fou") || strings.HasPrefix(t.Type, "gue")
			if localPort > 0 && spec.UsesPorts != "" && !sharedPortDriver {
				bindKey := localBind
				if strings.HasPrefix(t.Type, "wireguard") {
					bindKey = "*"
				}
				key := fmt.Sprintf("%s|%s|%d", bindKey, spec.UsesPorts, localPort)
				if prev, dup := usedPortBind[key]; dup {
					issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("port collision on %s with %s", key, prev)})
				} else {
					usedPortBind[key] = name
				}
			}

			noMuxKey := t.Type == "ipip4" || t.Type == "sit4" || t.Type == "ip6tnl" ||
				((strings.HasPrefix(t.Type, "gre") || strings.HasPrefix(t.Type, "gretap")) && asUint64(t.Params["gre_key"]) == 0)
			if noMuxKey {
				key := fmt.Sprintf("%s|%s|%s", t.Type, localBind, remoteEP)
				if prev, dup := usedStateless[key]; dup {
					issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("stateless endpoint collision %s with %s", key, prev)})
				} else {
					usedStateless[key] = name
				}
			}

			if strings.HasPrefix(t.Type, "esp") || strings.HasPrefix(t.Type, "ipsec-natt") {
				xid := asUint64(t.Params["xfrm_if_id"])
				if xid > 0 {
					if prev, dup := usedXFRM[xid]; dup {
						issues = append(issues, ValidationIssue{Tunnel: name, Reason: fmt.Sprintf("xfrm_if_id %d collision with %s", xid, prev)})
					} else {
						usedXFRM[xid] = name
					}
				}
			}
		}
	}

	return issues
}
