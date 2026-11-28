package tunnels

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func TestSpecExamplesAnd62JSONFields(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)

	privA, pubA, err := GenerateWireGuardKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	privB, pubB, err := GenerateWireGuardKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	psk, err := GenerateWireGuardPSK()
	if err != nil {
		t.Fatal(err)
	}

	wgeINI := `uuid=019e9b40-1000-7a11-8b22-001122334455
tunnel_id=1
description=WireGuard CGNAT 001a para matriz 002a
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v4
a_vlink_uuid=019e9af0-1000-7000-8000-000000000001
a_vlink_type=nat4
a_group=fibra-isp
a_interface=eth0
a_bw_up=250
a_bw_down=500
a_local=192.168.15.10/24
a_gateway=192.168.15.1
b_crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=ens192-v4
b_vlink_uuid=019e9ace-a992-79d2-9460-e33944a68428
b_vlink_type=wan4
b_group=isp-principal
b_interface=ens192
b_bw_up=1000
b_bw_down=1000
b_local=198.18.7.2/30
b_gateway=198.18.7.1
b_port=51820
a_privkey=` + privA + `
a_pubkey=` + pubA + `
b_privkey=` + privB + `
b_pubkey=` + pubB + `
psk=` + psk + `
`
	grxINI := `uuid=019e9b41-2000-7b33-9c44-5566778899aa
tunnel_id=42
description=GRE sobre IPv6 com key automatica 42
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v6
a_vlink_uuid=019e9af0-1000-7000-8000-000000000002
a_vlink_type=wan6
a_group=fibra-isp
a_interface=eth0
a_local=2001:db8:cafe::10/64
a_gateway=fe80::1
b_crid=40c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=pppoe-v6
b_vlink_uuid=019e9af5-9000-7111-8222-abcdef012345
b_vlink_type=wan6
b_group=isp-secundario
b_interface=pppoe0
b_mtu=1492
b_local=2001:db8:200::2/64
b_gateway=fe80::1
`
	vxmINI := `uuid=019e9b43-4000-7d77-be88-112233445566
network=dc-sp-vlan10
trusted_path=on
path_mtu=9000
mcast_group=239.255.1.123
dstport=4789
bridge=br-100123
members=003a,001a,002a
`
	_ = os.WriteFile(filepath.Join(dir, "wge-001a-002a.ini"), []byte(wgeINI), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "grx-001a-003b.ini"), []byte(grxINI), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "vxm-100123.ini"), []byte(vxmINI), 0o600)
	// Nome inválido invertido (002 >= 001) deve ser ignorado
	_ = os.WriteFile(filepath.Join(dir, "wge-002a-001a.ini"), []byte(wgeINI), 0o600)

	tuns, err := LoadTunnelsDir(dir, false, nil)
	if err != nil {
		t.Fatalf("LoadTunnelsDir: %v", err)
	}
	if len(tuns) != 3 {
		t.Fatalf("expected 3 valid tunnels, got %d", len(tuns))
	}

	wge := tuns["wge-001a-002a"]
	if wge.Overhead != 60 || wge.MTU != 1440 || wge.Keepalive != 15 {
		t.Fatalf("unexpected wge overhead/mtu/keepalive: %+v", wge)
	}
	if wge.AIPv4 != "169.254.0.5/30" || wge.BIPv4 != "169.254.0.6/30" ||
		wge.AIPv6 != "fd00:169:254::1:1/126" || wge.BIPv6 != "fd00:169:254::1:2/126" ||
		wge.ALLv6 != "fe80::169:254:1:1/64" || wge.BLLv6 != "fe80::169:254:1:2/64" {
		t.Fatalf("unexpected wge IPAM: a4=%s b4=%s a6=%s all6=%s", wge.AIPv4, wge.BIPv4, wge.AIPv6, wge.ALLv6)
	}
	if ok, reason := IsEligible(wge); !ok {
		t.Fatalf("expected wge eligible, got false (%s)", reason)
	}

	grx := tuns["grx-001a-003b"]
	if grx.PathMTU != 1492 || grx.Overhead != 56 || grx.MTU != 1436 || grx.TTL != 64 {
		t.Fatalf("unexpected grx metrics: path=%d ovh=%d mtu=%d ttl=%d", grx.PathMTU, grx.Overhead, grx.MTU, grx.TTL)
	}
	if grx.AIPv4 != "169.254.0.169/30" || grx.AIPv6 != "fd00:169:254::2a:1/126" {
		t.Fatalf("unexpected grx IPAM for tunnel_id=42: a4=%s a6=%s", grx.AIPv4, grx.AIPv6)
	}
	if ok, reason := IsEligible(grx); !ok {
		t.Fatalf("expected grx eligible, got false (%s)", reason)
	}

	vxm := tuns["vxm-100123"]
	if vxm.Overhead != 50 || vxm.MTU != 8950 || vxm.Params["members"] != "001a,002a,003a" {
		t.Fatalf("unexpected vxm: %+v", vxm)
	}
	if ok, reason := IsEligible(vxm); !ok {
		t.Fatalf("expected vxm eligible, got false (%s)", reason)
	}

	// Confere esquema estrito de 62 chaves sem null em p2p e mcast
	for _, item := range []Tunnel{wge, vxm} {
		raw, err := json.Marshal(item)
		if err != nil || strings.Contains(string(raw), "null") {
			t.Fatalf("JSON marshal error or null in %s: %s (%v)", item.Name, raw, err)
		}
		var root map[string]any
		_ = json.Unmarshal(raw, &root)
		if len(root) != 62 {
			t.Fatalf("%s: expected 62 root JSON keys, got %d", item.Name, len(root))
		}
	}

	// Validação cruzada local no servidor 001
	localVL := map[string]vlinks.VLink{
		"eth0-v4": {
			Name: "eth0-v4", UUID: "019e9af0-1000-7000-8000-000000000001", Status: "on",
			Type: "nat4", Network: "internet", Direction: "outbound", Group: "fibra-isp",
			Interface: "eth0", MTU: 1500, Local: "192.168.15.10/24", Bind: "192.168.15.10", Protocols: "all",
		},
		"eth0-v6": {
			Name: "eth0-v6", UUID: "019e9af0-1000-7000-8000-000000000002", Status: "on",
			Type: "wan6", Network: "internet", Direction: "both", Group: "fibra-isp",
			Interface: "eth0", MTU: 1500, Local: "2001:db8:cafe::10/64", Bind: "2001:db8:cafe::10",
			Endpoint: "2001:db8:cafe::10", Protocols: "all",
		},
	}
	issues := ValidateLocalTunnels("001", map[string]Tunnel{
		"wge-001a-002a": wge,
		"grx-001a-003b": grx,
	}, localVL)
	if len(issues) != 0 {
		t.Fatalf("expected 0 cross-validation issues, got %+v", issues)
	}
}
