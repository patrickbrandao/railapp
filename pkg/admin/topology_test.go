package admin

import (
	"testing"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
)

func TestBuildTopologyLSDBAndDijkstra(t *testing.T) {
	srvs := map[string]servers.Server{
		"001": {SRVID: "001", ID: 1, Name: "cloud01", Role: "core", Status: "on", Lo4: "169.254.252.1", Lo6: "fd00:169:254:255::1"},
		"002": {SRVID: "002", ID: 2, Name: "cloud02", Role: "core", Status: "on", Lo4: "169.254.252.2", Lo6: "fd00:169:254:255::2"},
		"003": {SRVID: "003", ID: 3, Name: "cloud03", Role: "core", Status: "on", Lo4: "169.254.252.3", Lo6: "fd00:169:254:255::3"},
	}

	tuns := map[string]tunnels.Tunnel{
		"wge-001a-002a": {Name: "wge-001a-002a", Status: "on", Type: "wireguard4", ASRVID: "001", BSRVID: "002", AIPv4: "169.254.0.5/30", BIPv4: "169.254.0.6/30", MTU: 1420, OSPFv2: true},
		"wge-001a-003a": {Name: "wge-001a-003a", Status: "on", Type: "wireguard4", ASRVID: "001", BSRVID: "003", AIPv4: "169.254.0.9/30", BIPv4: "169.254.0.10/30", MTU: 1420, OSPFv2: true},
		"wge-002a-003a": {Name: "wge-002a-003a", Status: "on", Type: "wireguard4", ASRVID: "002", BSRVID: "003", AIPv4: "169.254.0.13/30", BIPv4: "169.254.0.14/30", MTU: 1420, OSPFv2: true},
	}

	// Direto 001 -> 002 custa 5000, mas via 003 custa 1000 + 1200 = 2200!
	lsdbJSON := []byte(`{
		"routerId": "169.254.252.1",
		"routerLinkStates": {
			"areas": {
				"0.0.0.0": [
					{
						"advertisingRouter": "169.254.252.1",
						"routerLinks": {
							"link0": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.2", "routerInterfaceAddress": "169.254.0.5", "tos0Metric": 5000},
							"link1": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.3", "routerInterfaceAddress": "169.254.0.9", "tos0Metric": 1000}
						}
					},
					{
						"advertisingRouter": "169.254.252.3",
						"routerLinks": {
							"link0": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.1", "routerInterfaceAddress": "169.254.0.10", "tos0Metric": 1100},
							"link1": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.2", "routerInterfaceAddress": "169.254.0.14", "tos0Metric": 1200}
						}
					},
					{
						"advertisingRouter": "169.254.252.2",
						"routerLinks": {
							"link0": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.1", "routerInterfaceAddress": "169.254.0.6", "tos0Metric": 4800},
							"link1": {"linkType": "another Router (point-to-point)", "neighborRouterId": "169.254.252.3", "routerInterfaceAddress": "169.254.0.13", "tos0Metric": 1250}
						}
					}
				]
			}
		}
	}`)

	snap := BuildTopology("001", srvs, tuns, nil, lsdbJSON)
	if snap.Source != "lsdb" {
		t.Fatalf("expected source lsdb, got %q", snap.Source)
	}
	if len(snap.Nodes) != 3 || len(snap.Edges) != 6 {
		t.Fatalf("expected 3 nodes and 6 edges, got %d nodes and %d edges", len(snap.Nodes), len(snap.Edges))
	}

	p12 := snap.Matrix["001"]["002"]
	if !p12.Reachable || p12.TotalCost != 2200 || p12.Direct {
		t.Fatalf("expected indirect path 001->003->002 cost 2200, got %+v", p12)
	}
	if len(p12.Hops) != 3 || p12.Hops[0] != "001" || p12.Hops[1] != "003" || p12.Hops[2] != "002" {
		t.Fatalf("unexpected hops: %+v", p12.Hops)
	}
	if len(p12.Tunnels) != 2 || p12.Tunnels[0] != "wge-001a-003a" || p12.Tunnels[1] != "wge-002a-003a" {
		t.Fatalf("unexpected tunnels: %+v", p12.Tunnels)
	}

	p21 := snap.Matrix["002"]["001"]
	if !p21.Reachable || p21.TotalCost != 2350 {
		t.Fatalf("expected reverse path 002->003->001 cost 2350, got %+v", p21)
	}
}
