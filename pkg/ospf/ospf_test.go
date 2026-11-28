package ospf

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvmesh"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func TestConfigLoader18FieldsAndValidation(t *testing.T) {
	// Zero-config quando arquivo não existe
	cfg, err := LoadConfig("/nonexistent/path/ospf.ini", nil)
	if err != nil {
		t.Fatalf("expected zero-config success, got %v", err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(raw), "null") {
		t.Fatalf("unexpected marshal error or null: %s (%v)", raw, err)
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if len(m) != 18 {
		t.Fatalf("expected 18 JSON fields in Config, got %d", len(m))
	}
	if cfg.ProbePort != 48101 || cfg.ProbeInterval != 15 || cfg.ProbeBurst != 3 ||
		cfg.ProbeWindow != 8 || cfg.ProbeBestK != 3 || cfg.DeadInterval != 20 || cfg.BFDTxMS != 300 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Testa probe_port=48100 rejeitado, dead_interval <= hello_interval -> 4*hello_interval, faixas inválidas
	var warns []string
	warnFn := func(_ string, _ int, key, msg string) {
		warns = append(warns, key+":"+msg)
	}
	badINI := `status=INVALID
probe_port=48100
hello_interval=10
dead_interval=10
probe_window=4
probe_best_k=7
bfd_mult=1
unknown_var=abc
`
	c2 := ParseConfig("ospf.ini", []byte(badINI), warnFn)
	if c2.Status != "on" || c2.ProbePort != 48101 || c2.HelloInterval != 10 || c2.DeadInterval != 40 || c2.ProbeWindow != 4 || c2.ProbeBestK != 3 || c2.BFDMult != 3 {
		t.Fatalf("unexpected fallback values: %+v", c2)
	}
	if len(warns) != 6 {
		t.Fatalf("expected 6 warnings, got %d: %v", len(warns), warns)
	}
}

func TestCostFormulaFullSpecTable(t *testing.T) {
	// Toda a tabela normativa da seção 3.1 de specs/ospf.md
	cases := []struct {
		latUs int64
		want  uint16
	}{
		{0, 1},
		{1, 1},
		{3, 1},
		{4, 1},
		{7, 1},
		{8, 2}, // fronteira exata após 7 µs
		{50, 12},
		{100, 25},
		{150, 38},
		{250, 64},
		{300, 76},
		{500, 128},
		{750, 192},
		{950, 243},
		{1000, 256},
		{10000, 2560},
		{50000, 12800},
		{100000, 25600},
		{250000, 64000},
		{255000, 65280},
		{255992, 65533},
		{255993, 65534},
		{300000, 65534},
		{10_000_000_000, 65534},
	}
	for _, tc := range cases {
		got := CostFromLatencyUs(tc.latUs)
		if got != tc.want {
			t.Fatalf("CostFromLatencyUs(%d) = %d, want %d", tc.latUs, got, tc.want)
		}
		if got == MaxMetricCost {
			t.Fatalf("measured latency %d must never return MaxMetricCost 65535", tc.latUs)
		}
	}
}

func TestProbeCodecAnd3WaySeparation(t *testing.T) {
	tunUUIDStr := "019e9b40-1000-7a11-8b22-001122334455"
	tunUUID, err := UUIDToBytes(tunUUIDStr)
	if err != nil {
		t.Fatal(err)
	}

	orig := ProbePacket{
		MsgType:    MsgPong,
		Flags:      FlagInitClockSynced | FlagRespClockSynced,
		CycleID:    42,
		Seq:        2,
		TunnelUUID: tunUUID,
		T1WallNs:   1_700_000_000_000_000_000,
		T2WallNs:   1_700_000_000_005_000_000, // +5 ms
		T3WallNs:   1_700_000_000_005_050_000, // +50 µs proc
		T4WallNs:   1_700_000_000_025_050_000, // +20 ms volta
		AuxMonoNs:  50_000,
	}
	wire := orig.Encode()
	if len(wire) != 72 || string(wire[0:4]) != "ROSP" || wire[4] != 1 {
		t.Fatalf("unexpected wire header: %x", wire[:8])
	}

	dec, err := DecodeProbePacket(wire[:], tunUUID)
	if err != nil {
		t.Fatalf("DecodeProbePacket: %v", err)
	}
	if dec.CycleID != 42 || dec.Seq != 2 || dec.T1WallNs != orig.T1WallNs || dec.AuxMonoNs != 50_000 {
		t.Fatalf("decoded mismatch: %+v", dec)
	}

	// Descartes obrigatórios (§4.3)
	if _, err := DecodeProbePacket(wire[:71], tunUUID); err != ErrInvalidPacketSize {
		t.Fatalf("expected ErrInvalidPacketSize, got %v", err)
	}
	badMagic := wire
	badMagic[0] = 'X'
	if _, err := DecodeProbePacket(badMagic[:], tunUUID); err != ErrInvalidMagic {
		t.Fatalf("expected ErrInvalidMagic, got %v", err)
	}
	badVer := wire
	badVer[4] = 2
	if _, err := DecodeProbePacket(badVer[:], tunUUID); err != ErrInvalidVersion {
		t.Fatalf("expected ErrInvalidVersion, got %v", err)
	}
	var otherUUID [16]byte
	if _, err := DecodeProbePacket(wire[:], otherUUID); err != ErrTunnelUUIDMismatch {
		t.Fatalf("expected ErrTunnelUUIDMismatch, got %v", err)
	}

	// Caso 1: Relógios sincronizados com caminho assimétrico real (5 ms ida, 20 ms volta -> RTT_mono = 25 ms)
	rttMono, err := ComputeNetRTTMonoNs(25_050_000, 50_000)
	if err != nil || rttMono != 25_000_000 {
		t.Fatalf("unexpected rttMono=%d err=%v", rttMono, err)
	}
	ev, err := Evaluate3Way(orig.T1WallNs, orig.T2WallNs, orig.T3WallNs, orig.T4WallNs, rttMono, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Mode != ModeOneWay || ev.ItoRUs != 5000 || ev.RtoIUs != 20000 || ev.RTTUs != 25000 {
		t.Fatalf("unexpected asymmetric one-way eval: %+v", ev)
	}
	txA, rxA := ev.LocalSense(true)
	txB, rxB := ev.LocalSense(false)
	if txA != 5000 || rxA != 20000 || txB != 20000 || rxB != 5000 {
		t.Fatalf("LocalSense mismatch: A=(%d,%d) B=(%d,%d)", txA, rxA, txB, rxB)
	}

	// Caso 2: Desvio residual de relógio viola o piso de 5% do RTT (ex.: T2 aparenta ser antes de T1!) -> symmetric-fallback
	evSkew, err := Evaluate3Way(1_000_000_000, 990_000_000, 990_010_000, 1_002_010_000, 2_000_000, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if evSkew.Mode != ModeSymmetricFallback || evSkew.ItoRUs != 1000 || evSkew.RtoIUs != 1000 {
		t.Fatalf("expected symmetric-fallback 1000us/1000us on clock skew, got %+v", evSkew)
	}

	// Caso 3: Ponta sem sincronia NTP (initSynced=false) -> symmetric-fallback
	evUnsync, _ := Evaluate3Way(orig.T1WallNs, orig.T2WallNs, orig.T3WallNs, orig.T4WallNs, rttMono, false, true)
	if evUnsync.Mode != ModeSymmetricFallback || evUnsync.ItoRUs != 12500 || evUnsync.RtoIUs != 12500 {
		t.Fatalf("expected symmetric-fallback 12500us when unsynced, got %+v", evUnsync)
	}
}

func TestWindowBestKFailuresAndHysteresis(t *testing.T) {
	tr := NewTunnelTracker(8, 3, 5, 4)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	// Estado inicial: 65535 unmeasured
	snap0 := tr.Snapshot("wge-001a-002a", "002", "a", true, true, "point-to-point")
	if snap0.AppliedCost != 65535 || snap0.Mode != ModeUnmeasured {
		t.Fatalf("unexpected initial snapshot: %+v", snap0)
	}

	// Ciclo 1: rajada com 3 amostras (10ms, 18ms jitter, 11ms) -> consolida mínimo 10000us -> custo 2560 (sai de 65535 imediatamente!)
	cost, changed := tr.RecordCycle([]BurstSample{
		{RTTUs: 20000, TxUs: 10000, RxUs: 10000, Mode: ModeOneWay},
		{RTTUs: 36000, TxUs: 18000, RxUs: 18000, Mode: ModeOneWay},
		{RTTUs: 22000, TxUs: 11000, RxUs: 11000, Mode: ModeOneWay},
	}, now, false)
	if !changed || cost != 2560 {
		t.Fatalf("expected immediate transition 65535->2560, got cost=%d changed=%t", cost, changed)
	}

	// Ciclos 2..8: primeiros 3 ciclos formam a base (~10.0..10.2ms), depois picos passageiros (40ms, 35ms, 25ms)
	// são descartados pelo filtro K=3 menores e pequenas oscilações (<5%) são suprimidas pela histerese!
	txInputs := []int64{10100, 10200, 40000, 35000, 10050, 25000, 10150}
	for i, tx := range txInputs {
		c, ch := tr.RecordCycle([]BurstSample{{RTTUs: tx * 2, TxUs: tx, RxUs: tx, Mode: ModeOneWay}}, now.Add(time.Duration(i+1)*15*time.Second), false)
		if ch {
			t.Fatalf("cycle %d: expected hysteresis to suppress minor change (got cost=%d)", i+2, c)
		}
	}
	// As 3 menores da janela [10000, 10100, 10200, 40000, 35000, 10050, 25000, 10150] são 10000, 10050, 10100 -> média = 10050 -> calculated=2572, applied permanece 2560!
	snap := tr.Snapshot("wge-001a-002a", "002", "a", true, true, "point-to-point")
	if snap.SamplesCount != 8 || snap.TxBestAvgUs != 10050 || snap.CalculatedCost != 2572 || snap.AppliedCost != 2560 {
		t.Fatalf("unexpected window state after 8 cycles: %+v", snap)
	}

	// 1 falha isolada: NÃO esvazia janela nem vai a 65535
	c, ch := tr.RecordCycle(nil, now.Add(2*time.Minute), false)
	if ch || c != 2560 || tr.consecutiveFailures != 1 || len(tr.samples) != 8 {
		t.Fatalf("single failure must keep window intact: cost=%d ch=%t fails=%d", c, ch, tr.consecutiveFailures)
	}

	// 2ª falha consecutiva: esvazia janela e impõe 65535 imediatamente (mode="degraded")
	c, ch = tr.RecordCycle(nil, now.Add(2*time.Minute+15*time.Second), false)
	if !ch || c != MaxMetricCost || tr.mode != ModeDegraded || len(tr.samples) != 0 {
		t.Fatalf("2nd consecutive failure must empty window and set 65535 degraded: cost=%d ch=%t mode=%s len=%d", c, ch, tr.mode, len(tr.samples))
	}
}

func TestBlocklistPrecedenceOffVLinksAndDirectMutualExclusion(t *testing.T) {
	srv1 := servers.Server{
		SRVID: "001", ID: 1, UUID: "019e9a00-1000-7000-8000-000000000001",
		CRID: "10c0ffeec0ffeec0ffeec0ffeec0ffee", Status: "on", Role: "core",
		Name: "cloud01", Hostname: "cloud01.example.net",
		Address: "198.18.1.3,cloud01.example.net",
		Lo4:     "169.254.252.1", Lo6: "fd00:169:254:255::1",
	}
	srv2 := servers.Server{
		SRVID: "002", ID: 2, UUID: "019e9a00-1000-7000-8000-000000000002",
		CRID: "50c0ffeec0ffeec0ffeec0ffeec0ffee", Status: "on", Role: "core",
		Name: "cloud02", Hostname: "cloud02.example.net",
		Address: "cloud02.example.net",
		Lo4:     "169.254.252.2", Lo6: "fd00:169:254:255::2",
	}
	inv := map[string]servers.Server{"001": srv1, "002": srv2}

	// Inclui:
	// - vlink off (eth1-off) que DEVE entrar na blocklist;
	// - vlink na faixa 10.128.0.0/9 (10.140.0.10/24) que sustenta túnel encapsulado -> DENY FIRST sobre 10.128.0.0/9!
	// - vlink lan4 (vlan10) compartilhado simultaneamente por lan-001a-002b (direct4) e gre-001a-002b (encapsulado) -> direct4 DEVE ser suprimido!
	localVLs := map[string]vlinks.VLink{
		"eth0-v4": {
			Name: "eth0-v4", UUID: "019e9af0-1000-7000-8000-000000000001", Status: "on",
			Type: "wan4", Network: "internet", Direction: "both", Group: "isp1",
			Interface: "eth0", MTU: 1500, Local: "10.140.0.10/24", Gateway: "10.140.0.1",
			Bind: "10.140.0.10", Endpoint: "198.18.1.3", Protocols: "all",
		},
		"vlan10": {
			Name: "vlan10", UUID: "019e9af0-1000-7000-8000-000000000002", Status: "on",
			Type: "lan4", Network: "dc-lan", Direction: "both", Trusted: true, Group: "lan",
			Interface: "vlan10", MTU: 1500, Local: "10.200.10.1/24",
			Bind: "10.200.10.1", Endpoint: "10.200.10.1", Protocols: "all",
		},
		"eth1-off": {
			Name: "eth1-off", UUID: "019e9af0-1000-7000-8000-000000000003", Status: "off",
			Type: "wan4", Network: "internet", Direction: "both", Group: "isp2",
			Interface: "eth1", MTU: 1500, Local: "198.51.100.10/29", Gateway: "198.51.100.9",
			Bind: "198.51.100.10", Endpoint: "198.51.100.10", Protocols: "all",
		},
	}

	directTun, err := tunnels.ParseTunnel("lan", "lan-001b-002a", []byte(`uuid=019e9b42-3000-7c55-ad66-aabbccddeeff
network=dc-lan
a_vlink=vlan10
a_vlink_uuid=019e9af0-1000-7000-8000-000000000002
a_vlink_type=lan4
a_trusted=on
a_interface=vlan10
a_local=10.200.10.1/24
b_vlink=vlan10
b_vlink_type=lan4
b_trusted=on
b_interface=vlan10
b_local=10.200.10.2/24
`), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	greOnSameLAN, err := tunnels.ParseTunnel("gre", "gre-001b-002a", []byte(`uuid=019e9b42-3000-7c55-ad66-aabbccddee00
network=dc-lan
tunnel_id=10
a_vlink=vlan10
a_vlink_uuid=019e9af0-1000-7000-8000-000000000002
a_vlink_type=lan4
a_interface=vlan10
a_local=10.200.10.1/24
b_vlink=vlan10
b_vlink_type=lan4
b_interface=vlan10
b_local=10.200.10.2/24
`), false, nil)
	if err != nil {
		t.Fatal(err)
	}

	tuns := map[string]tunnels.Tunnel{
		"lan-001b-002a": directTun,
		"gre-001b-002a": greOnSameLAN,
	}

	dnsMap := map[string][]netip.Addr{
		"cloud01.example.net": {netip.MustParseAddr("198.18.1.3"), netip.MustParseAddr("2001:db8:1a01:4001::3")},
		"cloud02.example.net": {netip.MustParseAddr("198.18.2.78"), netip.MustParseAddr("2001:db8:b1ff:ffff::78")},
	}
	var suppressedLogs []string
	ps := BuildPolicySet(srv1, inv, localVLs, tuns, func(h string) []netip.Addr { return dnsMap[h] }, func(f string, a ...any) {
		suppressedLogs = append(suppressedLogs, fmt.Sprintf(f, a...))
	})

	// 1. Conflito direct4 vs gre4 detectado!
	if ps.SuppressedDirect["lan-001b-002a"] == "" || len(suppressedLogs) != 1 {
		t.Fatalf("expected lan-001b-002a to be suppressed due to gre-001b-002a: %+v", ps.SuppressedDirect)
	}
	if len(ps.AuthorizedDirectV4) != 0 {
		t.Fatalf("suppressed direct4 subnet must NOT be in AuthorizedDirectV4: %+v", ps.AuthorizedDirectV4)
	}

	// 2. Sub-rede 10.140.0.0/24 (dentro de 10.128.0.0/9), 10.200.10.0/24 (conflitante), 198.51.100.8/29 (vlink off) e DNS resolvidos DEVEM estar bloqueados!
	mustBlock := []string{
		"10.140.0.0/24",
		"10.140.0.99/32", // mais específico coberto por le 32
		"10.200.10.0/24",
		"198.51.100.10/32",
		"198.18.2.78/32",
		"2001:db8:b1ff:ffff::78/128",
	}
	for _, p := range mustBlock {
		if !ps.IsForbiddenPrefix(netip.MustParsePrefix(p)) {
			t.Fatalf("expected prefix %s to be FORBIDDEN, rules v4=%v v6=%v", p, ps.ForbiddenV4, ps.ForbiddenV6)
		}
	}

	// 3. Workload legítimo em 10.128.0.0/9 fora de vlinks (ex.: 10.210.5.0/24) e loopbacks RailApp NÃO estão bloqueados!
	mustAllow := []string{"10.210.5.0/24", "169.254.252.1/32", "fd00:169:254:255::1/128"}
	for _, p := range mustAllow {
		if ps.IsForbiddenPrefix(netip.MustParsePrefix(p)) {
			t.Fatalf("prefix %s must NOT be forbidden", p)
		}
	}

	// 4. SelectEligibleTunnels exclui lan-001b-002a mas inclui gre-001b-002a
	cfg := DefaultConfig()
	elig := SelectEligibleTunnels(cfg, srv1, inv, localVLs, tuns, ps, nil)
	if len(elig) != 1 || elig[0].Name != "gre-001b-002a" {
		t.Fatalf("expected only gre-001b-002a eligible, got %+v", elig)
	}
}

func TestFRRRenderGoldenSection10And7CloudNodes(t *testing.T) {
	// Cenário completo dos 7 nós reais de produção (CLOUD_INVENTORY.md)
	type nodeFixture struct {
		id  int
		fqdn string
		crid string
		v4   string
		gw4  string
		v6   string
		gw6  string
	}
	fixtures := []nodeFixture{
		{1, "cloud01.example.net", "10c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.1.3/27", "198.18.1.1", "2001:db8:1a01:4001::3/64", "2001:db8:1a01:4001::1"},
		{2, "cloud02.example.net", "50c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.2.78/28", "198.18.2.65", "2001:db8:b1ff:ffff::78/64", "2001:db8:b1ff:ffff::1"},
		{3, "cloud03.example.net", "90c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.3.82/28", "198.18.3.81", "2001:db8:beab:4001::82/64", "2001:db8:beab:4001::1"},
		{4, "cloud04.example.net", "80c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.4.70/28", "198.18.4.65", "2001:db8:ffff:1ac3::70/64", "2001:db8:ffff:1ac3::1"},
		{5, "cloud05.example.net", "20c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.5.78/27", "198.18.5.65", "2001:db8:beba:c0ca::78/64", "2001:db8:beba:c0ca::1"},
		{6, "cloud06.example.net", "30c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.3.225/31", "198.18.3.224", "2001:db8:ffe:fff4::225/64", "2001:db8:ffe:fff4::1"},
		{7, "cloud07.example.net", "70c0ffeec0ffeec0ffeec0ffeec0ffee", "198.18.6.254/30", "198.18.6.253", "2001:db8:ffff:ff20:45:226:109:254/64", "2001:db8:ffff:ff20:45:226:109:253"},
	}

	allSrvs := make(map[string]servers.Server)
	vlinksBySrv := make(map[string]map[string]vlinks.VLink)
	for _, nf := range fixtures {
		srvid := servers.FormatSRVID(nf.id)
		lo4, lo6 := servers.ComputeLoopbacks(nf.id)
		_, ip4, _ := vlinks.ParseCIDR(nf.v4, 4)
		_, ip6, _ := vlinks.ParseCIDR(nf.v6, 6)
		allSrvs[srvid] = servers.Server{
			SRVID: srvid, ID: nf.id, UUID: ini.NewUUIDv7(), CRID: nf.crid,
			Status: "on", Role: "core", Name: fmt.Sprintf("cloud%02d", nf.id),
			Hostname: nf.fqdn, Address: fmt.Sprintf("%s,%s,%s", ip4, ip6, nf.fqdn),
			Lo4: lo4, Lo6: lo6,
		}
		vlinksBySrv[srvid] = map[string]vlinks.VLink{
			"eth0-v4": {
				Name: "eth0-v4", UUID: fmt.Sprintf("019e9af0-1000-7000-8000-000000000%02d4", nf.id),
				Status: "on", Type: "wan4", Network: "internet", Direction: "both", Group: "eth0",
				Interface: "eth0", MTU: 1500, Local: nf.v4, Gateway: nf.gw4, Bind: ip4, Endpoint: ip4, Protocols: "all",
			},
			"eth0-v6": {
				Name: "eth0-v6", UUID: fmt.Sprintf("019e9af0-1000-7000-8000-000000000%02d6", nf.id),
				Status: "on", Type: "wan6", Network: "internet", Direction: "both", Group: "eth0",
				Interface: "eth0", MTU: 1500, Local: nf.v6, Gateway: nf.gw6, Bind: ip6, Endpoint: ip6, Protocols: "all",
			},
		}
	}

	planned, err := kvmesh.PlanAutoMesh(allSrvs, vlinksBySrv, nil)
	if err != nil || len(planned) != 21 {
		t.Fatalf("PlanAutoMesh expected 21 tunnels, got %d (%v)", len(planned), err)
	}
	localTuns001 := make(map[string]tunnels.Tunnel)
	for _, tun := range planned {
		if tunnels.LocalRole(tun, "001") != "" {
			localTuns001[tun.Name] = tun
		}
	}
	if len(localTuns001) != 6 {
		t.Fatalf("expected 6 tunnels on cloud01, got %d", len(localTuns001))
	}

	cfg := DefaultConfig()
	srv001 := allSrvs["001"]
	ps := BuildPolicySet(srv001, allSrvs, vlinksBySrv["001"], localTuns001, nil, nil)
	elig := SelectEligibleTunnels(cfg, srv001, allSrvs, vlinksBySrv["001"], localTuns001, ps, nil)
	if len(elig) != 6 {
		t.Fatalf("expected 6 eligible OSPF tunnels on cloud01, got %d", len(elig))
	}

	costs := map[string]uint16{
		"wge-001a-002a": CostFromLatencyUs(12798), // 3276 (exato exemplo §10!)
	}
	frrIfaces := BuildFRRInterfaces(cfg, elig, costs)
	conf := RenderFRRConf(cfg, srv001, ps, frrIfaces)
	daemons := RenderFRRDaemons()

	// Verificações estruturais obrigatórias da §10
	mustContain := []string{
		"# Managed by railapp-ospf\n",
		"hostname cloud01.example.net\n",
		"profile railapp-fast\n  detect-multiplier 3\n  transmit-interval 300\n  receive-interval 300\n  no echo-mode\n",
		"ip prefix-list RAILAPP_FORBIDDEN_V4 ",
		"198.18.1.0/27 le 32\n",
		"198.18.1.3/32\n",
		"198.18.1.1/32\n",
		"198.18.2.64/28 le 32\n",
		"198.18.3.224/31 le 32\n",
		"198.18.6.252/30 le 32\n",
		"ipv6 prefix-list RAILAPP_FORBIDDEN_V6 ",
		"2001:db8:1a01:4001::/64 le 128\n",
		"2001:db8:ffff:ff20:45:226:109:254/128\n",
		"route-map RAILAPP_OSPF4_EXPORT deny 10\n match ip address prefix-list RAILAPP_FORBIDDEN_V4\n",
		"route-map RAILAPP_OSPF4_EXPORT permit 20\n match ip address prefix-list RAILAPP_EXPORT_V4\n set metric 1\n set metric-type type-1\n",
		"route-map RAILAPP_OSPF6_EXPORT permit 20\n match ipv6 address prefix-list RAILAPP_EXPORT_V6\n set metric 1\n set metric-type type-1\n",
		"ip protocol ospf route-map RAILAPP_ZEBRA_OSPF4_IN\n",
		"ipv6 protocol ospf6 route-map RAILAPP_ZEBRA_OSPF6_IN\n",
		"interface lo\n ip ospf area 0.0.0.0 169.254.252.1\nexit\n",
		"interface wge-001a-002a\n ip ospf area 0.0.0.0\n ip ospf network point-to-point\n ip ospf hello-interval 5\n ip ospf dead-interval 20\n ip ospf cost 3276\n ip ospf bfd\n ip ospf bfd profile railapp-fast\n ipv6 ospf6 area 0.0.0.0\n ipv6 ospf6 network point-to-point\n ipv6 ospf6 hello-interval 5\n ipv6 ospf6 dead-interval 20\n ipv6 ospf6 cost 3276\n ipv6 ospf6 bfd profile railapp-fast\nexit\n",
		"interface wge-001a-003a\n ip ospf area 0.0.0.0\n ip ospf network point-to-point\n ip ospf hello-interval 5\n ip ospf dead-interval 20\n ip ospf cost 65535\n",
		"router ospf\n ospf router-id 169.254.252.1\n passive-interface default\n no passive-interface wge-001a-002a\n",
		" max-metric router-lsa on-startup 15\n redistribute connected metric-type 1 metric 1 route-map RAILAPP_OSPF4_EXPORT\n",
		"router ospf6\n ospf6 router-id 169.254.252.1\n redistribute connected route-map RAILAPP_OSPF6_EXPORT\n",
	}
	for _, sub := range mustContain {
		if !strings.Contains(conf, sub) {
			t.Fatalf("rendered frr.conf missing required block %q:\n%s", sub, conf)
		}
	}
	if strings.Contains(conf, "interface eth0\n") ||
		strings.Contains(conf, "no passive-interface lo\n") ||
		strings.Contains(conf, "interface lo\n ip ospf area 0.0.0.0\n") ||
		strings.Contains(conf, "interface lo\n ipv6 ospf6") {
		t.Fatalf("SECURITY VIOLATION: eth0 or unrestricted lo OSPF must NEVER appear in frr.conf:\n%s", conf)
	}

	// Verifica determinismo idêntico em renderizações repetidas
	if conf2 := RenderFRRConf(cfg, srv001, ps, frrIfaces); conf2 != conf {
		t.Fatalf("RenderFRRConf is non-deterministic")
	}

	for _, reqD := range []string{"zebra=yes\n", "ospfd=yes\n", "ospf6d=yes\n", "bfdd=yes\n", "babeld=no\n", "bgpd=no\n"} {
		if !strings.Contains(daemons, reqD) {
			t.Fatalf("daemons missing %q:\n%s", reqD, daemons)
		}
	}
}
