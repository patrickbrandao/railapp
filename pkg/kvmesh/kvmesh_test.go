package kvmesh

import (
	"context"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
)

func TestComputeDesiredPeersTopologyRules(t *testing.T) {
	mkSrv := func(id int, role, addr string) servers.Server {
		srvid := servers.FormatSRVID(id)
		lo4, lo6 := servers.ComputeLoopbacks(id)
		return servers.Server{
			ID: id, SRVID: srvid, UUID: ini.NewUUIDv7(),
			CRID: stringsRepeatHex(byte('0'+id%10), 32), Status: "on",
			Role: role, Name: "srv-" + srvid, Address: addr, Lo4: lo4, Lo6: lo6,
		}
	}
	inv := map[string]servers.Server{
		"001": mkSrv(1, "core", "10.0.0.1:48100"),
		"002": mkSrv(2, "core", "10.0.0.2:48100"),
		"003": mkSrv(3, "core", "10.0.0.3:48100"),
		"004": mkSrv(4, "edge", "10.0.0.4:48100"),
		"005": mkSrv(5, "edge", "10.0.0.5:48100"),
		"006": mkSrv(6, "satellite", ""),
	}

	// Core 001 inicia para 002 e 003 (001 < 002, 003)
	p1 := ComputeDesiredPeers(inv["001"], inv, 48100)
	if len(p1) != 2 || p1["peer-002"].Host == "" || p1["peer-003"].Host == "" {
		t.Fatalf("unexpected peers for core 001: %+v", p1)
	}
	// Core 003 não inicia para 001 nem 002
	p3 := ComputeDesiredPeers(inv["003"], inv, 48100)
	if len(p3) != 0 {
		t.Fatalf("expected 0 outbound peers for highest core 003, got %+v", p3)
	}
	// Edge 004 conecta apenas nos 3 cores
	p4 := ComputeDesiredPeers(inv["004"], inv, 48100)
	if len(p4) != 3 {
		t.Fatalf("expected edge 004 to connect to 3 cores, got %d", len(p4))
	}
	// Satellite 006: 2 edges + fallback 3 cores = 5 conexões
	p6 := ComputeDesiredPeers(inv["006"], inv, 48100)
	if len(p6) != 5 {
		t.Fatalf("expected satellite 006 to connect to 2 edges + 3 fallback cores = 5, got %d", len(p6))
	}
}

func stringsRepeatHex(c byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	b[0] = 'a'
	return string(b)
}

func TestBootstrapJoinVLinksAndAutoMeshEndToEnd(t *testing.T) {
	base := t.TempDir()
	gpsPath := filepath.Join(base, "gps-location")
	_ = os.WriteFile(gpsPath, []byte("-23.550520,-46.633308\n"), 0o644)
	t.Setenv("GPS_LOCATION_FILE", gpsPath)

	setupNode := func(idx int, crid string) (*Orchestrator, *kvsync.Engine, *httptest.Server, string) {
		nDir := filepath.Join(base, "node"+strconv.Itoa(idx))
		etcDir := filepath.Join(nDir, "etc")
		midPath := filepath.Join(nDir, "machine-id")
		_ = os.MkdirAll(etcDir, 0o755)
		_ = os.WriteFile(midPath, []byte(crid+"\n"), 0o644)

		st, err := kvsync.OpenStore(filepath.Join(nDir, "kvsync.db"), 0)
		if err != nil {
			t.Fatal(err)
		}
		eng := kvsync.NewEngine(st, ini.NewUUIDv7(), "")
		ts := httptest.NewServer(eng.Handler())
		u, _ := url.Parse(ts.URL)
		host, portStr, _ := net.SplitHostPort(u.Host)
		port, _ := strconv.Atoi(portStr)

		// Pré-configura server.ini com role=core e address apontando para o httptest.Server
		_ = os.WriteFile(filepath.Join(etcDir, "server.ini"), []byte("role=core\naddress="+u.Host+"\n"), 0o644)

		orch := NewOrchestrator(Config{
			Workspace:     "railapp",
			EtcDir:        etcDir,
			MachineIDPath: midPath,
			DefaultPort:   port,
		}, eng)
		_ = host
		return orch, eng, ts, u.Host
	}

	o1, e1, s1, addr1 := setupNode(1, "10c0ffeec0ffeec0ffeec0ffeec0ffee")
	defer s1.Close()
	defer e1.Close()
	defer e1.Store().Close()

	o2, e2, s2, _ := setupNode(2, "50c0ffeec0ffeec0ffeec0ffeec0ffee")
	defer s2.Close()
	defer e2.Close()
	defer e2.Store().Close()

	// Descoberta simulada de vlinks dual-stack públicos nos 2 nós
	if _, err := DiscoverFromSystemInterfaces([]SystemInterface{{
		Name: "eth0", MTU: 1500,
		IPv4CIDRs: []string{"198.18.1.3/27"}, DefaultGW4: "198.18.1.1",
		IPv6CIDRs: []string{"2001:db8:1a01:4001::3/64"}, DefaultGW6: "2001:db8:1a01:4001::1",
	}}, o1.cfg.VLinksDir(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := DiscoverFromSystemInterfaces([]SystemInterface{{
		Name: "eth0", MTU: 1500,
		IPv4CIDRs: []string{"198.18.2.78/28"}, DefaultGW4: "198.18.2.65",
		IPv6CIDRs: []string{"2001:db8:b1ff:ffff::78/64"}, DefaultGW6: "2001:db8:b1ff:ffff::1",
	}}, o2.cfg.VLinksDir(), false); err != nil {
		t.Fatal(err)
	}

	// Bootstrap nó 1
	srv1, err := o1.BootstrapLocal("cloud01.example.net")
	if err != nil {
		t.Fatalf("BootstrapLocal: %v", err)
	}
	if srv1.ID != 1 || srv1.SRVID != "001" {
		t.Fatalf("unexpected srv1: %+v", srv1)
	}

	// Join nó 2 via nó 1
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	srv2, err := o2.JoinViaSeed(ctx, addr1, "cloud02.example.net")
	if err != nil {
		t.Fatalf("JoinViaSeed: %v", err)
	}
	if srv2.ID != 2 || srv2.SRVID != "002" {
		t.Fatalf("unexpected srv2: %+v", srv2)
	}

	// Reconcilia ambos para conectar peer-002 (001 -> 002) e propagar vlinks
	_ = o1.ReconcileOnce()
	_ = o2.ReconcileOnce()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		items, _, _ := e1.Store().ListKeys("railapp", kvsync.KeysQuery{Prefix: "vlinks/"})
		if len(items) == 4 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Planeja e aplica auto-mesh no nó 001
	planned, err := o1.PlanMesh(true)
	if err != nil {
		t.Fatalf("PlanMesh: %v", err)
	}
	if len(planned) != 1 || planned[0].Name != "wge-001a-002a" {
		t.Fatalf("expected 1 tunnel wge-001a-002a (deduped group=eth0), got %+v", planned)
	}

	// Aguarda propagação e materialização em node2/etc/tunnels/wge-001a-002a.ini
	tun2Path := filepath.Join(o2.cfg.TunnelsDir(), "wge-001a-002a.ini")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = o2.ReconcileOnce()
		if st, err := os.Stat(tun2Path); err == nil && st.Mode().Perm() == 0o600 {
			loaded, err := tunnels.LoadTunnelsDir(o2.cfg.TunnelsDir(), false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if ok, reason := tunnels.IsEligible(loaded["wge-001a-002a"]); !ok {
				t.Fatalf("materialized tunnel not eligible: %s", reason)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("tunnel wge-001a-002a was not materialized on node 2")
}
