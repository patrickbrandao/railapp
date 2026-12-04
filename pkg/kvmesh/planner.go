package kvmesh

import (
	"fmt"
	"sort"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

const BaseWireGuardPort = 51820

type candidatePair struct {
	vlA      vlinks.VLink
	vlB      vlinks.VLink
	slotA    string
	slotB    string
	tunType  string
	priority int // menor é melhor
}

func selectTunnelProtocol(a, b vlinks.VLink) (string, int, bool) {
	if !vlinks.AreCompatible(a, b) {
		return "", 0, false
	}
	fam := vlinks.Family(a.Type)

	// 1. Adjacência direta L2/L3 confiável (direct4 / direct6)
	if a.Trusted && b.Trusted {
		if a.Type == "lan4" && b.Type == "lan4" {
			return "direct4", 10, true
		}
		if a.Type == "lan6" && b.Type == "lan6" {
			return "direct6", 11, true
		}
	}

	// 2. WireGuard (wireguard4 / wireguard6)
	pa := vlinks.ExpandProtocols(a)
	pb := vlinks.ExpandProtocols(b)
	wgTok := fmt.Sprintf("wireguard%d", fam)
	if !pa[wgTok] || !pb[wgTok] {
		return "", 0, false
	}

	hasNAT := a.Type == "nat4" || a.Type == "nat6" || b.Type == "nat4" || b.Type == "nat6" ||
		a.Direction != "both" || b.Direction != "both"
	if !hasNAT {
		// Sem NAT em ambos os lados: prefere wireguard4 (overhead 60) sobre wireguard6 (overhead 80)
		if fam == 4 {
			return "wireguard4", 20, true
		}
		return "wireguard6", 21, true
	}
	// Com NAT unilateral: funcional via WireGuard roaming, mas menor prioridade frente a wan6 sem NAT no mesmo group
	if fam == 4 {
		return "wireguard4", 30, true
	}
	return "wireguard6", 31, true
}

// PlanAutoMesh gera deterministicamente novos túneis Fase 1 (direct* / wireguard*) para todos os pares de servidores ativos,
// evitando duplicar pares (a_group, b_group) já atendidos em existingTunnels.
func PlanAutoMesh(
	allServers map[string]servers.Server,
	vlinksByServer map[string]map[string]vlinks.VLink,
	existingTunnels map[string]tunnels.Tunnel,
) ([]tunnels.Tunnel, error) {
	// Filtra e ordena servidores elegíveis
	var activeSrvs []servers.Server
	for _, s := range allServers {
		if servers.IsEligible(s, allServers) {
			activeSrvs = append(activeSrvs, s)
		}
	}
	sort.Slice(activeSrvs, func(i, j int) bool {
		return activeSrvs[i].SRVID < activeSrvs[j].SRVID
	})

	usedTunnelIDs := make(map[int]bool)
	usedPorts := make(map[string]bool)     // "srvid|port" (WireGuard faz bind wildcard dual-stack no kernel Linux)
	coveredGroups := make(map[string]bool) // "srvidA|srvidB|groupA|groupB"
	existingNames := make(map[string]bool)

	for name, t := range existingTunnels {
		existingNames[name] = true
		if t.Status != "on" {
			continue
		}
		if t.TunnelID > 0 {
			usedTunnelIDs[t.TunnelID] = true
		}
		if t.Kind == "p2p" {
			gk := fmt.Sprintf("%s|%s|%s|%s", t.ASRVID, t.BSRVID, t.AGroup, t.BGroup)
			coveredGroups[gk] = true
			if t.APort > 0 {
				usedPorts[fmt.Sprintf("%s|%d", t.ASRVID, t.APort)] = true
			}
			if t.BPort > 0 {
				usedPorts[fmt.Sprintf("%s|%d", t.BSRVID, t.BPort)] = true
			}
		}
	}

	allocTunnelID := func() (int, error) {
		for id := 1; id <= 16127; id++ {
			if !usedTunnelIDs[id] {
				usedTunnelIDs[id] = true
				return id, nil
			}
		}
		return 0, fmt.Errorf("tunnel_id pool exhausted (1..16127)")
	}

	allocUDPPort := func(srvid string, vl vlinks.VLink) (int, error) {
		if vl.Type == "nat4" || vl.Type == "nat6" || vl.Direction == "outbound" {
			return 0, nil
		}
		for p := BaseWireGuardPort; p <= 65535; p++ {
			if !vlinks.PortAllowed(vl.UDPDPorts, p) {
				continue
			}
			key := fmt.Sprintf("%s|%d", srvid, p)
			if !usedPorts[key] {
				usedPorts[key] = true
				return p, nil
			}
		}
		return 0, fmt.Errorf("no free UDP port available on server %s vlink %s", srvid, vl.Name)
	}

	var created []tunnels.Tunnel

	for i := 0; i < len(activeSrvs); i++ {
		for j := i + 1; j < len(activeSrvs); j++ {
			srvA := activeSrvs[i]
			srvB := activeSrvs[j]
			vlsA := vlinksByServer[srvA.SRVID]
			vlsB := vlinksByServer[srvB.SRVID]
			if len(vlsA) == 0 || len(vlsB) == 0 {
				continue
			}

			slots4A, slots6A := vlinks.ComputeSlots(vlsA)
			slots4B, slots6B := vlinks.ComputeSlots(vlsB)

			var candidates []candidatePair
			for _, vlA := range vlsA {
				for _, vlB := range vlsB {
					ttype, prio, ok := selectTunnelProtocol(vlA, vlB)
					if !ok {
						continue
					}
					fam := vlinks.Family(vlA.Type)
					var sA, sB string
					if fam == 6 {
						sA, sB = slots6A[vlA.Name], slots6B[vlB.Name]
					} else {
						sA, sB = slots4A[vlA.Name], slots4B[vlB.Name]
					}
					if sA == "" || sB == "" {
						continue
					}
					candidates = append(candidates, candidatePair{
						vlA:      vlA,
						vlB:      vlB,
						slotA:    sA,
						slotB:    sB,
						tunType:  ttype,
						priority: prio,
					})
				}
			}

			sort.Slice(candidates, func(a, b int) bool {
				if candidates[a].priority != candidates[b].priority {
					return candidates[a].priority < candidates[b].priority
				}
				if candidates[a].slotA != candidates[b].slotA {
					return candidates[a].slotA < candidates[b].slotA
				}
				return candidates[a].slotB < candidates[b].slotB
			})

			for _, cand := range candidates {
				gk := fmt.Sprintf("%s|%s|%s|%s", srvA.SRVID, srvB.SRVID, cand.vlA.Group, cand.vlB.Group)
				if coveredGroups[gk] {
					continue
				}
				pfx, _ := tunnels.PrefixForType(cand.tunType)
				tunName := fmt.Sprintf("%s-%s%s-%s%s", pfx, srvA.SRVID, cand.slotA, srvB.SRVID, cand.slotB)
				if existingNames[tunName] {
					coveredGroups[gk] = true
					continue
				}

				raw := TunnelBuilderInput{
					Name:    tunName,
					Type:    cand.tunType,
					SrvA:    srvA,
					SrvB:    srvB,
					VLinkA:  cand.vlA,
					VLinkB:  cand.vlB,
					AllocID: allocTunnelID,
					AllocPt: allocUDPPort,
				}
				tun, err := buildPlannedTunnel(raw)
				if err != nil {
					return nil, err
				}
				coveredGroups[gk] = true
				existingNames[tunName] = true
				created = append(created, tun)
			}
		}
	}

	return created, nil
}

// TunnelBuilderInput agrupa os insumos para construir um túnel planejado validado.
type TunnelBuilderInput struct {
	Name    string
	Type    string
	SrvA    servers.Server
	SrvB    servers.Server
	VLinkA  vlinks.VLink
	VLinkB  vlinks.VLink
	AllocID func() (int, error)
	AllocPt func(srvid string, vl vlinks.VLink) (int, error)
}

func buildPlannedTunnel(in TunnelBuilderInput) (tunnels.Tunnel, error) {
	isDirect := in.Type == "direct4" || in.Type == "direct6"
	tunID := 0
	var aPort, bPort int
	var err error
	params := make(map[string]any)
	keepalive := 0

	if !isDirect {
		tunID, err = in.AllocID()
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		aPort, err = in.AllocPt(in.SrvA.SRVID, in.VLinkA)
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		bPort, err = in.AllocPt(in.SrvB.SRVID, in.VLinkB)
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		privA, pubA, err := tunnels.GenerateWireGuardKeyPair()
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		privB, pubB, err := tunnels.GenerateWireGuardKeyPair()
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		psk, err := tunnels.GenerateWireGuardPSK()
		if err != nil {
			return tunnels.Tunnel{}, err
		}
		params["a_privkey"] = privA
		params["a_pubkey"] = pubA
		params["b_privkey"] = privB
		params["b_pubkey"] = pubB
		params["psk"] = psk
		keepalive = 25
		if in.VLinkA.Type == "nat4" || in.VLinkA.Type == "nat6" || in.VLinkB.Type == "nat4" || in.VLinkB.Type == "nat6" {
			keepalive = 15
		}
	}

	seed := tunnels.Tunnel{
		Name:        in.Name,
		UUID:        ini.NewUUIDv7(),
		Status:      "on",
		Kind:        "p2p",
		Type:        in.Type,
		Network:     in.VLinkA.Network,
		Description: fmt.Sprintf("Auto-mesh %s %s (%s) <-> %s (%s)", in.Type, in.SrvA.Name, in.VLinkA.Name, in.SrvB.Name, in.VLinkB.Name),
		TunnelID:    tunID,
		DF:          "unset",
		Keepalive:   keepalive,
		OSPFv2:      in.Type != "direct6",
		OSPFv3:      in.Type != "direct4",
		BGP:         false,
		ACRID:       in.SrvA.CRID,
		AVLink:      in.VLinkA.Name,
		AVLinkUUID:  in.VLinkA.UUID,
		AVLinkType:  in.VLinkA.Type,
		ADirection:  in.VLinkA.Direction,
		ATrusted:    in.VLinkA.Trusted,
		AGroup:      in.VLinkA.Group,
		AInterface:  in.VLinkA.Interface,
		AMTU:        in.VLinkA.MTU,
		ABWUp:       in.VLinkA.BWUp,
		ABWDown:     in.VLinkA.BWDown,
		ALocal:      in.VLinkA.Local,
		AGateway:    in.VLinkA.Gateway,
		ABind:       in.VLinkA.Bind,
		AEndpoint:   in.VLinkA.Endpoint,
		APort:       aPort,
		BCRID:       in.SrvB.CRID,
		BVLink:      in.VLinkB.Name,
		BVLinkUUID:  in.VLinkB.UUID,
		BVLinkType:  in.VLinkB.Type,
		BDirection:  in.VLinkB.Direction,
		BTrusted:    in.VLinkB.Trusted,
		BGroup:      in.VLinkB.Group,
		BInterface:  in.VLinkB.Interface,
		BMTU:        in.VLinkB.MTU,
		BBWUp:       in.VLinkB.BWUp,
		BBWDown:     in.VLinkB.BWDown,
		BLocal:      in.VLinkB.Local,
		BGateway:    in.VLinkB.Gateway,
		BBind:       in.VLinkB.Bind,
		BEndpoint:   in.VLinkB.Endpoint,
		BPort:       bPort,
		Params:      params,
	}

	iniBytes := tunnels.FormatINI(seed)
	resolved, err := tunnels.ParseTunnel("auto-mesh:"+in.Name, in.Name, iniBytes, false, nil)
	if err != nil {
		return tunnels.Tunnel{}, err
	}
	return resolved, nil
}
