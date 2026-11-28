package tunnels

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func extractOrderedJSONKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		t.Fatalf("expected JSON object start, got %v (%v)", tok, err)
	}
	var keys []string
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			t.Fatalf("read key token: %v", err)
		}
		k, ok := kTok.(string)
		if !ok {
			t.Fatalf("expected string key, got %T", kTok)
		}
		keys = append(keys, k)
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil {
			t.Fatalf("skip value for %s: %v", k, err)
		}
	}
	return keys
}

func TestSpecExamplesAnd65JSONFields(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)

	// Exatamente os 4 exemplos normativos de specs/tunnels.md seção 10.1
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
a_privkey=WBe3lwkChz2kWhIYl2/7TDCvH081vq5UHbzXlcJ29VA=
a_pubkey=J1eQKNoXOGH8dKNmDpqbo/zNXgFZcIi+k0atnz8WgRc=
b_privkey=IGoeH0b3aXRsKG6CfKNlP+w82I4mFgJ3nCyeRC1Qh20=
b_pubkey=Qo/S1nlTW8ye9Lq1IQn4mkHTYD31dTEiA2x+jzDyRgA=
psk=qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU=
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
a_bw_up=250
a_bw_down=500
a_local=2001:db8:cafe::10/64
a_gateway=fe80::1
b_crid=40c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=pppoe-v6
b_vlink_uuid=019e9af5-9000-7111-8222-abcdef012345
b_vlink_type=wan6
b_group=isp-secundario
b_interface=pppoe0
b_mtu=1492
b_bw_up=300
b_bw_down=600
b_local=2001:db8:200::2/64
b_gateway=fe80::1
`
	lanINI := `uuid=019e9b42-3000-7c55-ad66-aabbccddeeff
network=dc-sp-vlan10
description=Adjacencia direta L2/L3 no rack SP1
a_crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=vlan10
a_vlink_uuid=019e9ad2-3300-7ee1-a222-ccddeeff0001
a_vlink_type=lan4
a_trusted=on
a_group=lan-interna
a_interface=vlan10
a_mtu=9000
a_bw_up=10000
a_bw_down=10000
a_local=10.10.0.1/24
b_crid=a0c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=vlan10
b_vlink_uuid=019e9ad2-3300-7ee1-a222-ccddeeff0011
b_vlink_type=lan4
b_trusted=on
b_group=lan-interna
b_interface=vlan10
b_mtu=9000
b_bw_up=10000
b_bw_down=10000
b_local=10.10.0.2/24
`
	vxmINI := `uuid=019e9b43-4000-7d77-be88-112233445566
network=dc-sp-vlan10
description=DVS VXLAN Multicast de containers SP1
trusted_path=on
path_mtu=9000
mcast_group=239.255.1.123
dstport=4789
bridge=br-100123
members=003a,001a,002a
`
	_ = os.WriteFile(filepath.Join(dir, "wge-001a-002a.ini"), []byte(wgeINI), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "grx-001a-003b.ini"), []byte(grxINI), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "lan-001a-002a.ini"), []byte(lanINI), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "vxm-100123.ini"), []byte(vxmINI), 0o600)
	// Nome inválido invertido (002 >= 001) deve ser ignorado
	_ = os.WriteFile(filepath.Join(dir, "wge-002a-001a.ini"), []byte(wgeINI), 0o600)

	tuns, err := LoadTunnelsDir(dir, false, nil)
	if err != nil {
		t.Fatalf("LoadTunnelsDir: %v", err)
	}
	if len(tuns) != 4 {
		t.Fatalf("expected 4 valid tunnels, got %d", len(tuns))
	}

	expectedOrder := []string{
		"name", "uuid", "status", "kind", "prefix", "type", "family", "layer",
		"encrypted", "trusted_path", "network", "description", "tunnel_id",
		"path_mtu", "overhead", "mtu", "ttl", "df", "keepalive",
		"ospfv2", "ospfv3", "bgp",
		"a_srvid", "a_slot", "a_crid", "a_vlink", "a_vlink_uuid", "a_vlink_type",
		"a_direction", "a_trusted", "a_group", "a_interface", "a_mtu", "a_bw_up",
		"a_bw_down", "a_local", "a_gateway", "a_bind", "a_endpoint", "a_port",
		"a_ipv4", "a_ipv6", "a_llv6",
		"b_srvid", "b_slot", "b_crid", "b_vlink", "b_vlink_uuid", "b_vlink_type",
		"b_direction", "b_trusted", "b_group", "b_interface", "b_mtu", "b_bw_up",
		"b_bw_down", "b_local", "b_gateway", "b_bind", "b_endpoint", "b_port",
		"b_ipv4", "b_ipv6", "b_llv6",
		"params",
	}
	if len(expectedOrder) != 65 {
		t.Fatalf("test sanity: expectedOrder has %d keys", len(expectedOrder))
	}

	// Verifica contagem = 65, ausência de null, ordem exata da §8 e roundtrip FormatINI
	for _, name := range []string{"grx-001a-003b", "lan-001a-002a", "vxm-100123", "wge-001a-002a"} {
		item := tuns[name]
		raw, err := json.Marshal(item)
		if err != nil || strings.Contains(string(raw), "null") {
			t.Fatalf("JSON marshal error or null in %s: %s (%v)", item.Name, raw, err)
		}
		gotKeys := extractOrderedJSONKeys(t, raw)
		if !reflect.DeepEqual(gotKeys, expectedOrder) {
			t.Fatalf("%s: JSON key order mismatch:\ngot:  %v\nwant: %v", name, gotKeys, expectedOrder)
		}

		// Verifica emissão das 3 flags no writer FormatINI e roundtrip idempotente
		iniOut := string(FormatINI(item))
		for _, flagKey := range []string{"ospfv2=", "ospfv3=", "bgp="} {
			if !strings.Contains(iniOut, flagKey) {
				t.Fatalf("%s: FormatINI missing %s in:\n%s", name, flagKey, iniOut)
			}
		}
		rt, err := ParseTunnel("rt:"+name, name, []byte(iniOut), false, nil)
		if err != nil {
			t.Fatalf("%s: roundtrip ParseTunnel failed: %v", name, err)
		}
		rtRaw, _ := json.Marshal(rt)
		if !bytes.Equal(raw, rtRaw) {
			t.Fatalf("%s: roundtrip JSON mismatch:\ngot:  %s\nwant: %s", name, rtRaw, raw)
		}
	}

	// Compara campo a campo com o JSON normativo de specs/tunnels.md §10.2
	const specSection10JSON = `{
  "grx-001a-003b": {
    "name": "grx-001a-003b",
    "uuid": "019e9b41-2000-7b33-9c44-5566778899aa",
    "status": "on",
    "kind": "p2p",
    "prefix": "grx",
    "type": "gre6",
    "family": 6,
    "layer": "l3",
    "encrypted": false,
    "trusted_path": false,
    "network": "internet",
    "description": "GRE sobre IPv6 com key automatica 42",
    "tunnel_id": 42,
    "path_mtu": 1492,
    "overhead": 56,
    "mtu": 1436,
    "ttl": 64,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": true,
    "ospfv3": true,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "eth0-v6",
    "a_vlink_uuid": "019e9af0-1000-7000-8000-000000000002",
    "a_vlink_type": "wan6",
    "a_direction": "both",
    "a_trusted": false,
    "a_group": "fibra-isp",
    "a_interface": "eth0",
    "a_mtu": 1500,
    "a_bw_up": 250,
    "a_bw_down": 500,
    "a_local": "2001:db8:cafe::10/64",
    "a_gateway": "fe80::1",
    "a_bind": "2001:db8:cafe::10",
    "a_endpoint": "2001:db8:cafe::10",
    "a_port": 0,
    "a_ipv4": "169.254.0.169/30",
    "a_ipv6": "fd00:169:254::2a:1/126",
    "a_llv6": "fe80::169:254:2a:1/64",
    "b_srvid": "003",
    "b_slot": "b",
    "b_crid": "40c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "pppoe-v6",
    "b_vlink_uuid": "019e9af5-9000-7111-8222-abcdef012345",
    "b_vlink_type": "wan6",
    "b_direction": "both",
    "b_trusted": false,
    "b_group": "isp-secundario",
    "b_interface": "pppoe0",
    "b_mtu": 1492,
    "b_bw_up": 300,
    "b_bw_down": 600,
    "b_local": "2001:db8:200::2/64",
    "b_gateway": "fe80::1",
    "b_bind": "2001:db8:200::2",
    "b_endpoint": "2001:db8:200::2",
    "b_port": 0,
    "b_ipv4": "169.254.0.170/30",
    "b_ipv6": "fd00:169:254::2a:2/126",
    "b_llv6": "fe80::169:254:2a:2/64",
    "params": {
      "gre_key": 42,
      "gre_csum": false,
      "gre_seq": false,
      "encaplimit": 4
    }
  },
  "lan-001a-002a": {
    "name": "lan-001a-002a",
    "uuid": "019e9b42-3000-7c55-ad66-aabbccddeeff",
    "status": "on",
    "kind": "p2p",
    "prefix": "lan",
    "type": "direct4",
    "family": 4,
    "layer": "native",
    "encrypted": false,
    "trusted_path": true,
    "network": "dc-sp-vlan10",
    "description": "Adjacencia direta L2/L3 no rack SP1",
    "tunnel_id": 0,
    "path_mtu": 9000,
    "overhead": 0,
    "mtu": 9000,
    "ttl": 0,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": true,
    "ospfv3": false,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "vlan10",
    "a_vlink_uuid": "019e9ad2-3300-7ee1-a222-ccddeeff0001",
    "a_vlink_type": "lan4",
    "a_direction": "both",
    "a_trusted": true,
    "a_group": "lan-interna",
    "a_interface": "vlan10",
    "a_mtu": 9000,
    "a_bw_up": 10000,
    "a_bw_down": 10000,
    "a_local": "10.10.0.1/24",
    "a_gateway": "",
    "a_bind": "10.10.0.1",
    "a_endpoint": "10.10.0.1",
    "a_port": 0,
    "a_ipv4": "10.10.0.1/24",
    "a_ipv6": "",
    "a_llv6": "",
    "b_srvid": "002",
    "b_slot": "a",
    "b_crid": "a0c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "vlan10",
    "b_vlink_uuid": "019e9ad2-3300-7ee1-a222-ccddeeff0011",
    "b_vlink_type": "lan4",
    "b_direction": "both",
    "b_trusted": true,
    "b_group": "lan-interna",
    "b_interface": "vlan10",
    "b_mtu": 9000,
    "b_bw_up": 10000,
    "b_bw_down": 10000,
    "b_local": "10.10.0.2/24",
    "b_gateway": "",
    "b_bind": "10.10.0.2",
    "b_endpoint": "10.10.0.2",
    "b_port": 0,
    "b_ipv4": "10.10.0.2/24",
    "b_ipv6": "",
    "b_llv6": "",
    "params": {}
  },
  "vxm-100123": {
    "name": "vxm-100123",
    "uuid": "019e9b43-4000-7d77-be88-112233445566",
    "status": "on",
    "kind": "mcast",
    "prefix": "vxm",
    "type": "vxlan-mcast4",
    "family": 4,
    "layer": "l2",
    "encrypted": false,
    "trusted_path": true,
    "network": "dc-sp-vlan10",
    "description": "DVS VXLAN Multicast de containers SP1",
    "tunnel_id": 0,
    "path_mtu": 9000,
    "overhead": 50,
    "mtu": 8950,
    "ttl": 64,
    "df": "unset",
    "keepalive": 0,
    "ospfv2": false,
    "ospfv3": false,
    "bgp": false,
    "a_srvid": "",
    "a_slot": "",
    "a_crid": "",
    "a_vlink": "",
    "a_vlink_uuid": "",
    "a_vlink_type": "",
    "a_direction": "",
    "a_trusted": false,
    "a_group": "",
    "a_interface": "",
    "a_mtu": 0,
    "a_bw_up": 0,
    "a_bw_down": 0,
    "a_local": "",
    "a_gateway": "",
    "a_bind": "",
    "a_endpoint": "",
    "a_port": 0,
    "a_ipv4": "",
    "a_ipv6": "",
    "a_llv6": "",
    "b_srvid": "",
    "b_slot": "",
    "b_crid": "",
    "b_vlink": "",
    "b_vlink_uuid": "",
    "b_vlink_type": "",
    "b_direction": "",
    "b_trusted": false,
    "b_group": "",
    "b_interface": "",
    "b_mtu": 0,
    "b_bw_up": 0,
    "b_bw_down": 0,
    "b_local": "",
    "b_gateway": "",
    "b_bind": "",
    "b_endpoint": "",
    "b_port": 0,
    "b_ipv4": "",
    "b_ipv6": "",
    "b_llv6": "",
    "params": {
      "vni": 100123,
      "mcast_group": "239.255.1.123",
      "dstport": 4789,
      "bridge": "br-100123",
      "learning": true,
      "udp_csum": false,
      "members": "001a,002a,003a"
    }
  },
  "wge-001a-002a": {
    "name": "wge-001a-002a",
    "uuid": "019e9b40-1000-7a11-8b22-001122334455",
    "status": "on",
    "kind": "p2p",
    "prefix": "wge",
    "type": "wireguard4",
    "family": 4,
    "layer": "l3",
    "encrypted": true,
    "trusted_path": false,
    "network": "internet",
    "description": "WireGuard CGNAT 001a para matriz 002a",
    "tunnel_id": 1,
    "path_mtu": 1500,
    "overhead": 60,
    "mtu": 1440,
    "ttl": 0,
    "df": "unset",
    "keepalive": 15,
    "ospfv2": true,
    "ospfv3": true,
    "bgp": false,
    "a_srvid": "001",
    "a_slot": "a",
    "a_crid": "60c0ffeec0ffeec0ffeec0ffeec0ffee",
    "a_vlink": "eth0-v4",
    "a_vlink_uuid": "019e9af0-1000-7000-8000-000000000001",
    "a_vlink_type": "nat4",
    "a_direction": "outbound",
    "a_trusted": false,
    "a_group": "fibra-isp",
    "a_interface": "eth0",
    "a_mtu": 1500,
    "a_bw_up": 250,
    "a_bw_down": 500,
    "a_local": "192.168.15.10/24",
    "a_gateway": "192.168.15.1",
    "a_bind": "192.168.15.10",
    "a_endpoint": "",
    "a_port": 0,
    "a_ipv4": "169.254.0.5/30",
    "a_ipv6": "fd00:169:254::1:1/126",
    "a_llv6": "fe80::169:254:1:1/64",
    "b_srvid": "002",
    "b_slot": "a",
    "b_crid": "a0c0ffeec0ffeec0ffeec0ffeec0ffee",
    "b_vlink": "ens192-v4",
    "b_vlink_uuid": "019e9ace-a992-79d2-9460-e33944a68428",
    "b_vlink_type": "wan4",
    "b_direction": "both",
    "b_trusted": false,
    "b_group": "isp-principal",
    "b_interface": "ens192",
    "b_mtu": 1500,
    "b_bw_up": 1000,
    "b_bw_down": 1000,
    "b_local": "198.18.7.2/30",
    "b_gateway": "198.18.7.1",
    "b_bind": "198.18.7.2",
    "b_endpoint": "198.18.7.2",
    "b_port": 51820,
    "b_ipv4": "169.254.0.6/30",
    "b_ipv6": "fd00:169:254::1:2/126",
    "b_llv6": "fe80::169:254:1:2/64",
    "params": {
      "a_privkey": "WBe3lwkChz2kWhIYl2/7TDCvH081vq5UHbzXlcJ29VA=",
      "a_pubkey": "J1eQKNoXOGH8dKNmDpqbo/zNXgFZcIi+k0atnz8WgRc=",
      "b_privkey": "IGoeH0b3aXRsKG6CfKNlP+w82I4mFgJ3nCyeRC1Qh20=",
      "b_pubkey": "Qo/S1nlTW8ye9Lq1IQn4mkHTYD31dTEiA2x+jzDyRgA=",
      "psk": "qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU="
    }
  }
}`

	gotCollectionRaw, err := json.Marshal(tuns)
	if err != nil {
		t.Fatal(err)
	}
	var gotMap, wantMap map[string]any
	if err := json.Unmarshal(gotCollectionRaw, &gotMap); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(specSection10JSON), &wantMap); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMap, wantMap) {
		gotPretty, _ := json.MarshalIndent(gotMap, "", "  ")
		wantPretty, _ := json.MarshalIndent(wantMap, "", "  ")
		t.Fatalf("collection JSON diverges from specs/tunnels.md §10.2:\ngot:\n%s\nwant:\n%s", gotPretty, wantPretty)
	}

	// Confere também o exemplo estrutural de specs/tunnels.md §8
	sec8INI := "uuid=019e9b40-1000-7a11-8b22-001122334455\ntunnel_id=1\nkeepalive=15\n"
	sec8Tun, err := ParseTunnel("sec8", "wge-001a-002a", []byte(sec8INI), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sec8Tun.OSPFv2 || !sec8Tun.OSPFv3 || sec8Tun.BGP || sec8Tun.MTU != 1440 || sec8Tun.Overhead != 60 {
		t.Fatalf("unexpected §8 example resolution: %+v", sec8Tun)
	}

	// Elegibilidade e validação cruzada local no servidor 001 (usando chaves WireGuard matematicamente válidas)
	privA, pubA, _ := GenerateWireGuardKeyPair()
	privB, pubB, _ := GenerateWireGuardKeyPair()
	wgeValid := tuns["wge-001a-002a"]
	wgeValid.Params["a_privkey"] = privA
	wgeValid.Params["a_pubkey"] = pubA
	wgeValid.Params["b_privkey"] = privB
	wgeValid.Params["b_pubkey"] = pubB
	if ok, reason := IsEligible(wgeValid); !ok {
		t.Fatalf("expected wgeValid eligible, got false (%s)", reason)
	}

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
		"wge-001a-002a": wgeValid,
		"grx-001a-003b": tuns["grx-001a-003b"],
	}, localVL)
	if len(issues) != 0 {
		t.Fatalf("expected 0 cross-validation issues, got %+v", issues)
	}
}

func TestRoutingFlagsRestrictionsAndWarnings(t *testing.T) {
	// 1. mcast com ospfv2=on, ospfv3=true, bgp=1 -> todos forçados a false com 3 warnings
	var warns []string
	warnFn := func(_ string, _ int, key, msg string) {
		warns = append(warns, key+":"+msg)
	}
	mcast, err := ParseTunnel("vxm.ini", "vxm-100", []byte("uuid=019e9b43-4000-7d77-be88-112233445566\nospfv2=on\nospfv3=true\nbgp=1\n"), false, warnFn)
	if err != nil {
		t.Fatal(err)
	}
	if mcast.OSPFv2 || mcast.OSPFv3 || mcast.BGP {
		t.Fatalf("mcast flags must all be false: %+v", mcast)
	}
	if len(warns) != 3 {
		t.Fatalf("expected 3 warnings on mcast true flags, got %d: %v", len(warns), warns)
	}

	// 2. ipip4 (somente IPv4 interno) com ospfv3=true -> ospfv2=true, ospfv3=false (com warning)
	warns = nil
	ipi, err := ParseTunnel("ipi.ini", "ipi-001a-002a", []byte("uuid=019e9b43-4000-7d77-be88-112233445566\ntunnel_id=5\nospfv3=true\nbgp=on\n"), false, warnFn)
	if err != nil {
		t.Fatal(err)
	}
	if !ipi.OSPFv2 || ipi.OSPFv3 || !ipi.BGP {
		t.Fatalf("unexpected ipip4 flags: ospfv2=%t ospfv3=%t bgp=%t", ipi.OSPFv2, ipi.OSPFv3, ipi.BGP)
	}
	if len(warns) != 1 || !strings.HasPrefix(warns[0], "ospfv3:") {
		t.Fatalf("expected 1 ospfv3 warning on ipip4, got %v", warns)
	}

	// 3. direct6 (somente IPv6 interno) com ospfv2=1 -> ospfv2=false (com warning), ospfv3=true
	warns = nil
	lax, err := ParseTunnel("lax.ini", "lax-001a-002a", []byte("uuid=019e9b43-4000-7d77-be88-112233445566\na_local=fd00:10::1/64\nb_local=fd00:10::2/64\nospfv2=1\n"), false, warnFn)
	if err != nil {
		t.Fatal(err)
	}
	if lax.OSPFv2 || !lax.OSPFv3 || lax.BGP {
		t.Fatalf("unexpected direct6 flags: ospfv2=%t ospfv3=%t bgp=%t", lax.OSPFv2, lax.OSPFv3, lax.BGP)
	}
	if len(warns) != 1 || !strings.HasPrefix(warns[0], "ospfv2:") {
		t.Fatalf("expected 1 ospfv2 warning on direct6, got %v", warns)
	}

	// 4. p2p sem nenhum endereço interno (tunnel_id=0 sem override) com bgp=true -> todos false
	warns = nil
	emptyIP, err := ParseTunnel("wge.ini", "wge-001a-002a", []byte("uuid=019e9b43-4000-7d77-be88-112233445566\ntunnel_id=0\nospfv2=true\nospfv3=true\nbgp=true\n"), false, warnFn)
	if err != nil {
		t.Fatal(err)
	}
	if emptyIP.OSPFv2 || emptyIP.OSPFv3 || emptyIP.BGP {
		t.Fatalf("expected all flags false when no inner IP is present, got %+v", emptyIP)
	}
	if len(warns) != 3 {
		t.Fatalf("expected 3 warnings when no inner IP is present, got %v", warns)
	}
}
