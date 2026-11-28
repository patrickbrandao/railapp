package ospf

import (
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLive3WayUDPProbeEngineEndToEnd(t *testing.T) {
	// Abre duas portas efêmeras em 127.0.0.1 para testar o protocolo 3-way real (PING -> PONG -> ACK)
	// entre Ponta A e Ponta B sem precisar de privilégios de root no macOS.
	cA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	portA := cA.LocalAddr().(*net.UDPAddr).Port
	_ = cA.Close()

	cB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	portB := cB.LocalAddr().(*net.UDPAddr).Port
	_ = cB.Close()

	localFactory := func(_ string, _ int, localIP string, port int) (*net.UDPConn, error) {
		return net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(localIP), Port: port})
	}
	syncedClock := func() (bool, int64) { return true, 250 }

	poolA := newSocketPool(localFactory)
	defer poolA.closeAll()
	poolB := newSocketPool(localFactory)
	defer poolB.closeAll()

	tunUUID := "019e9b40-1000-7a11-8b22-001122334455"
	cfgA := DefaultConfig()
	cfgA.ProbePort = portA
	cfgA.ProbeInterval = 5

	cfgB := DefaultConfig()
	cfgB.ProbePort = portB
	cfgB.ProbeInterval = 5

	specA := EligibleTunnel{
		Name: "wge-001a-002a", IfaceName: "lo0", TunnelUUID: tunUUID,
		Type: "wireguard4", Layer: "l3", Role: "a", PeerSRVID: "002",
		OSPFv2: true, OSPFv3: true, NetworkType: "point-to-point",
		ProbeFamily: 4, LocalIP: "127.0.0.1", RemoteIP: "127.0.0.1",
	}
	specB := specA
	specB.Role = "b"
	specB.PeerSRVID = "001"

	doneA := make(chan uint16, 4)
	doneB := make(chan uint16, 4)

	wB, err := newTunnelProbeWorker(cfgB, specB, portA, poolB, syncedClock, func(_ string, cost uint16, changed bool) {
		if changed {
			select {
			case doneB <- cost:
			default:
			}
		}
	}, nil)
	if err != nil {
		t.Fatalf("start worker B: %v", err)
	}
	defer wB.Stop()

	wA, err := newTunnelProbeWorker(cfgA, specA, portB, poolA, syncedClock, func(_ string, cost uint16, changed bool) {
		if changed {
			select {
			case doneA <- cost:
			default:
			}
		}
	}, nil)
	if err != nil {
		t.Fatalf("start worker A: %v", err)
	}
	defer wA.Stop()

	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()

	var costA, costB uint16
	for costA == 0 || costB == 0 {
		select {
		case c := <-doneA:
			costA = c
		case c := <-doneB:
			costB = c
		case <-timeout.C:
			t.Fatalf("timed out waiting for 3-way PING->PONG->ACK convergence (costA=%d, costB=%d)", costA, costB)
		}
	}

	if costA == MaxMetricCost || costB == MaxMetricCost || costA < MinOperationalCost || costB < MinOperationalCost {
		t.Fatalf("expected measured operational costs in [1, 65534], got costA=%d costB=%d", costA, costB)
	}
	snapA := wA.Snapshot()
	snapB := wB.Snapshot()
	if snapA.SamplesCount != 1 || snapB.SamplesCount != 1 || snapA.ConsecutiveFailures != 0 || snapB.ConsecutiveFailures != 0 {
		t.Fatalf("unexpected snapshots: A=%+v B=%+v", snapA, snapB)
	}
}

func TestRuntimeHelpersStateSysctlNFTAndRouteLeakAudit(t *testing.T) {
	// 1. State JSON sem null (§11.2)
	tmp := filepath.Join(t.TempDir(), "ospf-state.json")
	st := RuntimeState{
		UpdatedAt:        "2026-11-28T18:00:00Z",
		SRVID:            "001",
		RouterID:         "169.254.252.1",
		ClockSynced:      true,
		ClockEsterrorUs:  350,
		OSPFv2Enabled:    true,
		OSPFv3Enabled:    true,
		BFDEnabled:       true,
		Overload:         false,
		ForbiddenV4Count: 21,
		ForbiddenV6Count: 21,
		Tunnels: map[string]TunnelRuntimeState{
			"wge-001a-002a": {
				Name: "wge-001a-002a", PeerSRVID: "002", Role: "a",
				OSPFv2: true, OSPFv3: true, NetworkType: "point-to-point",
				Mode: ModeOneWay, SamplesCount: 8, RTTMinUs: 25410,
				TxBestAvgUs: 12798, RxBestAvgUs: 12612,
				CalculatedCost: 3276, AppliedCost: 3276,
				LastProbeAt: "2026-11-28T18:00:00Z",
			},
		},
	}
	if err := WriteRuntimeState(tmp, st); err != nil {
		t.Fatal(err)
	}
	loaded, err := ReadRuntimeState(tmp)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(loaded)
	if strings.Contains(string(raw), "null") {
		t.Fatalf("RuntimeState JSON contains null: %s", raw)
	}
	if loaded.Tunnels["wge-001a-002a"].AppliedCost != 3276 {
		t.Fatalf("unexpected loaded state: %+v", loaded)
	}

	// 2. Sysctl e NFT renderers
	sysConf := RenderSysctlConf([]string{"wge-001a-002a", "wge-001a-003a"})
	for _, want := range []string{
		"net.ipv4.ip_forward = 1",
		"net.ipv6.conf.all.forwarding = 1",
		"net.ipv4.conf.all.rp_filter = 0",
		"net.ipv4.fib_multipath_hash_policy = 1",
		"net.ipv6.fib_multipath_hash_policy = 1",
		"net.ipv4.icmp_errors_use_inbound_ifaddr = 1",
		"-net.ipv4.conf.wge-001a-002a.rp_filter = 0",
	} {
		if !strings.Contains(sysConf, want) {
			t.Fatalf("sysctl conf missing %q:\n%s", want, sysConf)
		}
	}

	nftConf := RenderNFTRuleset()
	if !strings.Contains(nftConf, "table inet railapp_ospf") || !strings.Contains(nftConf, "tcp option maxseg size set rt mtu") {
		t.Fatalf("unexpected nft ruleset:\n%s", nftConf)
	}

	// 3. Auditoria de vazamento de rotas OSPF (railappctl ospf routes)
	ps := PolicySet{
		ForbiddenV4: []PrefixRule{
			{Prefix: netip.MustParsePrefix("198.18.1.0/27"), Le: 32},
			{Prefix: netip.MustParsePrefix("10.140.0.0/24"), Le: 32}, // vlink dentro de 10.128.0.0/9!
		},
		ForbiddenV6: []PrefixRule{
			{Prefix: netip.MustParsePrefix("2001:db8:1a01:4001::/64"), Le: 128},
		},
	}

	validRoutes := []string{
		"169.254.252.2/32",
		"169.254.0.8/30",
		"10.200.1.1/32",
		"fd00:169:254:255::2/128",
		"fd00:169:254::2:0/126",
	}
	for _, r := range validRoutes {
		if ok, reason := AuditOSPFRoutePrefix(r, ps); !ok {
			t.Fatalf("expected valid OSPF route %s, got leak: %s", r, reason)
		}
	}

	leakedRoutes := []string{
		"default",
		"0.0.0.0/0",
		"::/0",
		"198.18.1.3/32",
		"10.140.0.10/32", // DENY FIRST sobre 10.128.0.0/9!
		"10.0.0.1/32",    // fora de 10.128.0.0/9!
		"192.168.1.0/24",
		"2001:db8:1a01:4001::3/128",
	}
	for _, r := range leakedRoutes {
		if ok, _ := AuditOSPFRoutePrefix(r, ps); ok {
			t.Fatalf("expected route %s to be rejected as underlay leak / out-of-policy!", r)
		}
	}
}
