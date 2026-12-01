package admin

import (
	"container/heap"
	"encoding/json"
	"math"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
)

const ospfMaxMetric = 65535

// TopologyNode representa um servidor no grafo OSPF da malha.
type TopologyNode struct {
	SRVID         string  `json:"srvid"`
	Name          string  `json:"name"`
	Hostname      string  `json:"hostname"`
	Role          string  `json:"role"`
	Status        string  `json:"status"`
	Lo4           string  `json:"lo4"`
	Lo6           string  `json:"lo6"`
	Online        bool    `json:"online"`
	Overload      bool    `json:"overload"`
	ClockSynced   bool    `json:"clock_synced"`
	ActiveTunnels int     `json:"active_tunnels"`
	AvgLatencyMS  float64 `json:"avg_latency_ms"`
}

// TopologyEdge representa uma aresta direcionada (From -> To) no grafo OSPF.
type TopologyEdge struct {
	ID           string  `json:"id"`
	FromSRVID    string  `json:"from_srvid"`
	ToSRVID      string  `json:"to_srvid"`
	TunnelName   string  `json:"tunnel_name"`
	TunnelType   string  `json:"tunnel_type"`
	Cost         int     `json:"cost"`
	EstLatencyMS float64 `json:"est_latency_ms"`
	RTTMinMS     float64 `json:"rtt_min_ms"`
	TxAvgMS      float64 `json:"tx_avg_ms"`
	RxAvgMS      float64 `json:"rx_avg_ms"`
	Mode         string  `json:"mode"`
	Source       string  `json:"source"` // "lsdb" | "telemetry" | "manifest"
	LocalIP      string  `json:"local_ip"`
	MTU          int     `json:"mtu"`
	Failures     int     `json:"failures"`
}

// ShortestPath representa o caminho mínimo OSPF entre dois servidores.
type ShortestPath struct {
	FromSRVID    string   `json:"from_srvid"`
	ToSRVID      string   `json:"to_srvid"`
	ToName       string   `json:"to_name"`
	Reachable    bool     `json:"reachable"`
	Direct       bool     `json:"direct"`
	TotalCost    int      `json:"total_cost"`
	EstLatencyMS float64  `json:"est_latency_ms"`
	HopCount     int      `json:"hop_count"`
	Hops         []string `json:"hops"`
	Tunnels      []string `json:"tunnels"`
	StepCosts    []int    `json:"step_costs"`
}

// TopologySnapshot consolida o grafo OSPF completo e a matriz all-pairs de menores custos.
type TopologySnapshot struct {
	CollectedAt string                             `json:"collected_at"`
	Source      string                             `json:"source"`
	LocalSRVID  string                             `json:"local_srvid"`
	Nodes       []TopologyNode                     `json:"nodes"`
	Edges       []TopologyEdge                     `json:"edges"`
	Matrix      map[string]map[string]ShortestPath `json:"matrix"`
}

type lsdbLink struct {
	FromRouterID string
	ToRouterID   string
	LocalIP      string
	Cost         int
}

// ParseOSPFv2LSDB extrai arestas ponto-a-ponto do JSON de `vtysh -c "show ip ospf database router json"`.
func ParseOSPFv2LSDB(raw []byte) []lsdbLink {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		RouterLinkStates struct {
			Areas map[string][]struct {
				AdvertisingRouter string `json:"advertisingRouter"`
				RouterLinks       map[string]struct {
					LinkType               string `json:"linkType"`
					NeighborRouterID       string `json:"neighborRouterId"`
					RouterInterfaceAddress string `json:"routerInterfaceAddress"`
					Tos0Metric             int    `json:"tos0Metric"`
				} `json:"routerLinks"`
			} `json:"areas"`
		} `json:"routerLinkStates"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	var links []lsdbLink
	for _, lsas := range doc.RouterLinkStates.Areas {
		for _, lsa := range lsas {
			fromID := strings.TrimSpace(lsa.AdvertisingRouter)
			if fromID == "" {
				continue
			}
			// Ordena chaves de routerLinks para determinismo
			var linkKeys []string
			for k := range lsa.RouterLinks {
				linkKeys = append(linkKeys, k)
			}
			sort.Strings(linkKeys)
			for _, k := range linkKeys {
				rl := lsa.RouterLinks[k]
				if !strings.Contains(strings.ToLower(rl.LinkType), "point-to-point") {
					continue
				}
				toID := strings.TrimSpace(rl.NeighborRouterID)
				if toID == "" || toID == fromID {
					continue
				}
				cost := rl.Tos0Metric
				if cost <= 0 {
					cost = 1
				}
				links = append(links, lsdbLink{
					FromRouterID: fromID,
					ToRouterID:   toID,
					LocalIP:      strings.TrimSpace(rl.RouterInterfaceAddress),
					Cost:         cost,
				})
			}
		}
	}
	return links
}

// CostToLatencyMS converte custo OSPF (1 ms = 256 pontos, specs/ospf.md) para milissegundos.
func CostToLatencyMS(cost int) float64 {
	if cost <= 0 || cost >= ospfMaxMetric {
		return 0
	}
	return math.Round((float64(cost)*1000.0/256.0)/10.0) / 100.0
}

// BuildTopology monta o grafo completo OSPF e calcula os caminhos mínimos entre todos os pares de servidores.
func BuildTopology(
	localSRVID string,
	allServers map[string]servers.Server,
	allTunnels map[string]tunnels.Tunnel,
	telemetries map[string]NodeTelemetry,
	lsdbRaw []byte,
) TopologySnapshot {
	snap := TopologySnapshot{
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
		Source:      "manifest",
		LocalSRVID:  localSRVID,
		Nodes:       []TopologyNode{},
		Edges:       []TopologyEdge{},
		Matrix:      make(map[string]map[string]ShortestPath),
	}

	// Mapa lo4 -> srvid e srvid -> Server
	lo4ToSRVID := make(map[string]string, len(allServers))
	var srvIDs []string
	for srvid, s := range allServers {
		srvIDs = append(srvIDs, srvid)
		if s.Lo4 != "" {
			lo4ToSRVID[s.Lo4] = srvid
		}
	}
	sort.Strings(srvIDs)

	// Índice de túneis por (fromSRVID, toSRVID, localIP) e por (fromSRVID, toSRVID)
	type pairKey struct{ a, b string }
	tunsByPair := make(map[pairKey][]tunnels.Tunnel)
	tunByLocalIP := make(map[string]tunnels.Tunnel)
	for _, t := range allTunnels {
		if t.Status != "on" {
			continue
		}
		if t.ASRVID != "" && t.BSRVID != "" {
			tunsByPair[pairKey{t.ASRVID, t.BSRVID}] = append(tunsByPair[pairKey{t.ASRVID, t.BSRVID}], t)
			tunsByPair[pairKey{t.BSRVID, t.ASRVID}] = append(tunsByPair[pairKey{t.BSRVID, t.ASRVID}], t)
			if ip := stripCIDR(t.AIPv4); ip != "" {
				tunByLocalIP[t.ASRVID+"|"+ip] = t
			}
			if ip := stripCIDR(t.BIPv4); ip != "" {
				tunByLocalIP[t.BSRVID+"|"+ip] = t
			}
		}
	}

	// 1. Tenta construir arestas a partir do LSDB OSPF real (mais fiel ao roteamento ativo)
	edgeMap := make(map[string]TopologyEdge)
	lsdbLinks := ParseOSPFv2LSDB(lsdbRaw)
	if len(lsdbLinks) > 0 {
		snap.Source = "lsdb"
		for _, lnk := range lsdbLinks {
			fromSRV := lo4ToSRVID[lnk.FromRouterID]
			toSRV := lo4ToSRVID[lnk.ToRouterID]
			if fromSRV == "" || toSRV == "" {
				continue
			}
			var matchedTun tunnels.Tunnel
			var hasTun bool
			if lnk.LocalIP != "" {
				if t, ok := tunByLocalIP[fromSRV+"|"+lnk.LocalIP]; ok {
					matchedTun = t
					hasTun = true
				}
			}
			if !hasTun {
				if list := tunsByPair[pairKey{fromSRV, toSRV}]; len(list) > 0 {
					sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
					matchedTun = list[0]
					hasTun = true
				}
			}
			tunName := matchedTun.Name
			if tunName == "" {
				tunName = fromSRV + "->" + toSRV
			}
			edgeID := fromSRV + "->" + toSRV + ":" + tunName
			edge := TopologyEdge{
				ID:           edgeID,
				FromSRVID:    fromSRV,
				ToSRVID:      toSRV,
				TunnelName:   tunName,
				TunnelType:   matchedTun.Type,
				Cost:         lnk.Cost,
				EstLatencyMS: CostToLatencyMS(lnk.Cost),
				Source:       "lsdb",
				LocalIP:      lnk.LocalIP,
				MTU:          matchedTun.MTU,
			}
			enrichEdgeFromTelemetry(&edge, telemetries[fromSRV])
			edgeMap[edgeID] = edge
		}
	}

	// 2. Complementa (ou usa como fonte primária se LSDB indisponível) a partir das telemetrias ospf_state
	for srvid, tel := range telemetries {
		if !tel.OSPFStateAvailable {
			continue
		}
		if snap.Source == "manifest" && len(tel.OSPFState.Tunnels) > 0 {
			snap.Source = "telemetry"
		}
		for tunName, ts := range tel.OSPFState.Tunnels {
			if ts.PeerSRVID == "" {
				continue
			}
			edgeID := srvid + "->" + ts.PeerSRVID + ":" + tunName
			if _, exists := edgeMap[edgeID]; exists {
				continue
			}
			cost := int(ts.AppliedCost)
			if cost <= 0 {
				cost = int(ts.CalculatedCost)
			}
			if cost <= 0 {
				cost = ospfMaxMetric
			}
			tun := allTunnels[tunName]
			edge := TopologyEdge{
				ID:           edgeID,
				FromSRVID:    srvid,
				ToSRVID:      ts.PeerSRVID,
				TunnelName:   tunName,
				TunnelType:   tun.Type,
				Cost:         cost,
				EstLatencyMS: CostToLatencyMS(cost),
				RTTMinMS:     roundMS(ts.RTTMinUs),
				TxAvgMS:      roundMS(ts.TxBestAvgUs),
				RxAvgMS:      roundMS(ts.RxBestAvgUs),
				Mode:         ts.Mode,
				Source:       "telemetry",
				MTU:          tun.MTU,
				Failures:     ts.ConsecutiveFailures,
			}
			edgeMap[edgeID] = edge
		}
	}

	// 3. Se ainda não há arestas (ex.: ambiente sem FRR e sem telemetria), deriva dos manifestos de túneis
	if len(edgeMap) == 0 {
		for _, tun := range allTunnels {
			if tun.Status != "on" || (!tun.OSPFv2 && !tun.OSPFv3) || tun.ASRVID == "" || tun.BSRVID == "" {
				continue
			}
			for _, dir := range [][2]string{{tun.ASRVID, tun.BSRVID}, {tun.BSRVID, tun.ASRVID}} {
				id := dir[0] + "->" + dir[1] + ":" + tun.Name
				edgeMap[id] = TopologyEdge{
					ID:           id,
					FromSRVID:    dir[0],
					ToSRVID:      dir[1],
					TunnelName:   tun.Name,
					TunnelType:   tun.Type,
					Cost:         1000,
					EstLatencyMS: CostToLatencyMS(1000),
					Source:       "manifest",
					MTU:          tun.MTU,
				}
			}
		}
	}

	// Ordena arestas
	for _, e := range edgeMap {
		snap.Edges = append(snap.Edges, e)
	}
	sort.Slice(snap.Edges, func(i, j int) bool {
		if snap.Edges[i].FromSRVID != snap.Edges[j].FromSRVID {
			return snap.Edges[i].FromSRVID < snap.Edges[j].FromSRVID
		}
		if snap.Edges[i].ToSRVID != snap.Edges[j].ToSRVID {
			return snap.Edges[i].ToSRVID < snap.Edges[j].ToSRVID
		}
		return snap.Edges[i].TunnelName < snap.Edges[j].TunnelName
	})

	// Monta nós
	for _, srvid := range srvIDs {
		s := allServers[srvid]
		tel, hasTel := telemetries[srvid]
		node := TopologyNode{
			SRVID:    srvid,
			Name:     s.Name,
			Hostname: s.Hostname,
			Role:     s.Role,
			Status:   s.Status,
			Lo4:      s.Lo4,
			Lo6:      s.Lo6,
			Online:   hasTel && tel.Reachable,
		}
		if hasTel && tel.OSPFStateAvailable {
			node.Overload = tel.OSPFState.Overload
			node.ClockSynced = tel.OSPFState.ClockSynced
			node.ActiveTunnels = len(tel.OSPFState.Tunnels)
			var sum float64
			var cnt int
			for _, ts := range tel.OSPFState.Tunnels {
				if ts.TxBestAvgUs > 0 {
					sum += float64(ts.TxBestAvgUs) / 1000.0
					cnt++
				} else if ts.RTTMinUs > 0 {
					sum += float64(ts.RTTMinUs) / 2000.0
					cnt++
				}
			}
			if cnt > 0 {
				node.AvgLatencyMS = math.Round((sum/float64(cnt))*100) / 100
			}
		} else {
			// Conta arestas de saída conhecidas
			for _, e := range snap.Edges {
				if e.FromSRVID == srvid {
					node.ActiveTunnels++
				}
			}
		}
		snap.Nodes = append(snap.Nodes, node)
	}

	// 4. Roda Dijkstra all-pairs
	snap.Matrix = ComputeAllPairs(snap.Nodes, snap.Edges)
	return snap
}

func enrichEdgeFromTelemetry(edge *TopologyEdge, tel NodeTelemetry) {
	if !tel.OSPFStateAvailable {
		return
	}
	if ts, ok := tel.OSPFState.Tunnels[edge.TunnelName]; ok {
		edge.RTTMinMS = roundMS(ts.RTTMinUs)
		edge.TxAvgMS = roundMS(ts.TxBestAvgUs)
		edge.RxAvgMS = roundMS(ts.RxBestAvgUs)
		edge.Mode = ts.Mode
		edge.Failures = ts.ConsecutiveFailures
	}
}

func stripCIDR(cidr string) string {
	if cidr == "" {
		return ""
	}
	if p, err := netip.ParsePrefix(cidr); err == nil {
		return p.Addr().String()
	}
	if a, err := netip.ParseAddr(cidr); err == nil {
		return a.String()
	}
	return ""
}

func roundMS(us int64) float64 {
	if us <= 0 {
		return 0
	}
	return math.Round(float64(us)/10.0) / 100.0
}

type pqItem struct {
	srvid string
	cost  int
}

type minHeap []pqItem

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].cost < h[j].cost }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(pqItem)) }
func (h *minHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// ComputeAllPairs executa Dijkstra a partir de cada nó da malha, produzindo a matriz completa de caminhos mínimos.
func ComputeAllPairs(nodes []TopologyNode, edges []TopologyEdge) map[string]map[string]ShortestPath {
	nameByID := make(map[string]string, len(nodes))
	adj := make(map[string][]TopologyEdge, len(nodes))
	for _, n := range nodes {
		nameByID[n.SRVID] = n.Name
	}
	for _, e := range edges {
		if e.Cost <= 0 {
			continue
		}
		adj[e.FromSRVID] = append(adj[e.FromSRVID], e)
	}

	matrix := make(map[string]map[string]ShortestPath, len(nodes))
	for _, src := range nodes {
		row := make(map[string]ShortestPath, len(nodes))
		dist := make(map[string]int, len(nodes))
		prevNode := make(map[string]string, len(nodes))
		prevEdge := make(map[string]TopologyEdge, len(nodes))

		for _, n := range nodes {
			dist[n.SRVID] = math.MaxInt
		}
		dist[src.SRVID] = 0

		h := &minHeap{{srvid: src.SRVID, cost: 0}}
		heap.Init(h)

		for h.Len() > 0 {
			cur := heap.Pop(h).(pqItem)
			if cur.cost > dist[cur.srvid] {
				continue
			}
			for _, e := range adj[cur.srvid] {
				nd := cur.cost + e.Cost
				if nd < dist[e.ToSRVID] {
					dist[e.ToSRVID] = nd
					prevNode[e.ToSRVID] = cur.srvid
					prevEdge[e.ToSRVID] = e
					heap.Push(h, pqItem{srvid: e.ToSRVID, cost: nd})
				}
			}
		}

		for _, dst := range nodes {
			sp := ShortestPath{
				FromSRVID: src.SRVID,
				ToSRVID:   dst.SRVID,
				ToName:    nameByID[dst.SRVID],
				Hops:      []string{},
				Tunnels:   []string{},
				StepCosts: []int{},
			}
			if dst.SRVID == src.SRVID {
				sp.Reachable = true
				sp.Direct = true
				sp.TotalCost = 0
				sp.EstLatencyMS = 0
				sp.HopCount = 0
				sp.Hops = []string{src.SRVID}
				row[dst.SRVID] = sp
				continue
			}
			if dist[dst.SRVID] == math.MaxInt {
				sp.Reachable = false
				row[dst.SRVID] = sp
				continue
			}

			// Reconstrói o caminho de trás para frente
			var hops []string
			var tuns []string
			var stepCosts []int
			cur := dst.SRVID
			for cur != src.SRVID {
				hops = append(hops, cur)
				e := prevEdge[cur]
				tuns = append(tuns, e.TunnelName)
				stepCosts = append(stepCosts, e.Cost)
				cur = prevNode[cur]
			}
			hops = append(hops, src.SRVID)
			reverseStrings(hops)
			reverseStrings(tuns)
			reverseInts(stepCosts)

			sp.Reachable = true
			sp.TotalCost = dist[dst.SRVID]
			sp.EstLatencyMS = CostToLatencyMS(sp.TotalCost)
			sp.HopCount = len(tuns)
			sp.Direct = len(tuns) == 1
			sp.Hops = hops
			sp.Tunnels = tuns
			sp.StepCosts = stepCosts
			row[dst.SRVID] = sp
		}
		matrix[src.SRVID] = row
	}
	return matrix
}

func reverseStrings(s []string) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}

func reverseInts(s []int) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
