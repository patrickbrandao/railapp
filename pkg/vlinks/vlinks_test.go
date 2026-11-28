package vlinks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeProtocolsSpecMatrix(t *testing.T) {
	cases := []struct {
		vtype string
		gw    string
		raw   string
		want  string
	}{
		{"wan4", "45.1.1.1", "", "all"},
		{"wan4", "45.1.1.1", "all", "all"},
		{"wan4", "45.1.1.1", "udp", "udp4"},
		{"wan6", "2804::1", "udp,gre", "gre6,udp6"},
		{"wan4", "45.1.1.1", "wireguard", "wireguard4"},
		{"wan4", "45.1.1.1", "udp,-wireguard,-openvpn", "bareudp4,fou4,geneve4,gue4,ipsec-natt4,l2tp4,vxlan4"},
		{"wan4", "45.1.1.1", "all,-wireguard", "bareudp4,eoip4,erspan4,esp4,fou4,geneve4,gre4,gretap4,gue4,ipip4,ipsec-natt4,l2tp4,openvpn-udp4,sctp4,sit4,tcp4,vxlan4"},
		{"nat4", "192.168.1.1", "udp,gre4", "udp4"},
		{"nat4", "192.168.1.1", "gre4", "none"},
		{"lan4", "", "macsec,vxlan-mcast", "macsec,vxlan-mcast4"},
		{"lan4", "10.0.0.1", "macsec,vxlan-mcast", "vxlan-mcast4"},
		{"dnat4", "10.0.1.1", "udp,tcp,-wireguard", "bareudp4,fou4,geneve4,gue4,ipsec-natt4,l2tp4,openvpn-udp4,tcp4,vxlan4"},
		{"nat4", "192.168.1.1", "ipsec", "ipsec-natt4"},
	}

	for _, tc := range cases {
		got := NormalizeProtocols(tc.raw, tc.vtype, tc.gw, "test.ini", 1, nil)
		if got != tc.want {
			t.Fatalf("vtype=%s gw=%q raw=%q:\n  got:  %q\n  want: %q", tc.vtype, tc.gw, tc.raw, got, tc.want)
		}
	}
}

func TestVLinksFullResolutionAndCompatibility(t *testing.T) {
	dir := t.TempDir()

	// nat4 tentando forçar direction=both, endpoint e udp_dports
	natINI := `uuid=019e9af0-1000-7000-8000-000000000001
type=nat4
direction=both
group=fibra-isp
provider=BrisaNet
interface=eth0
local=192.168.15.10/24
gateway=192.168.15.1
endpoint=200.1.1.1
udp_dports=51820
`
	wan6INI := `uuid=019e9ace-a993-7411-8a12-91b2c3d4e5f6
group=isp-principal
local=2001:db8:0128:0000::2/64
gateway=2001:db8:128::1
`
	wan4PeerINI := `uuid=019e9ace-a992-79d2-9460-e33944a68428
type=wan4
interface=ens192
local=198.18.7.2/30
gateway=198.18.7.1
udp_dports=51000-51090, 052000
`
	_ = os.WriteFile(filepath.Join(dir, "eth0-v4.ini"), []byte(natINI), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ens192-v6.ini"), []byte(wan6INI), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ens192-v4.ini"), []byte(wan4PeerINI), 0o644)

	m, err := LoadVLinksDir(dir, false, nil)
	if err != nil {
		t.Fatalf("LoadVLinksDir: %v", err)
	}
	if len(m) != 3 {
		t.Fatalf("expected 3 vlinks, got %d", len(m))
	}

	nat := m["eth0-v4"]
	if nat.Direction != "outbound" || nat.Endpoint != "" || nat.UDPDPorts != "" || nat.Provider != "brisanet" {
		t.Fatalf("nat4 enforcement failed: %+v", nat)
	}

	w6 := m["ens192-v6"]
	if w6.Type != "wan6" || w6.Local != "2001:db8:128::2/64" || w6.Bind != "2001:db8:128::2" || w6.Endpoint != "2001:db8:128::2" {
		t.Fatalf("wan6 inference/RFC5952 failed: %+v", w6)
	}

	w4 := m["ens192-v4"]
	if w4.UDPDPorts != "51000-51090,52000" {
		t.Fatalf("unexpected udp_dports: %q", w4.UDPDPorts)
	}
	if !PortAllowed(w4.UDPDPorts, 51050) || PortAllowed(w4.UDPDPorts, 51820) {
		t.Fatalf("PortAllowed mismatch")
	}

	if !AreCompatible(nat, w4) {
		t.Fatalf("nat4 and wan4 must be compatible")
	}
	if AreCompatible(nat, nat) {
		t.Fatalf("nat4 <-> nat4 must be incompatible")
	}
	if AreCompatible(w4, w6) {
		t.Fatalf("IPv4 <-> IPv6 must be incompatible")
	}

	rawJSON, err := json.Marshal(w4)
	if err != nil || strings.Contains(string(rawJSON), "null") {
		t.Fatalf("JSON error or null: %s (%v)", rawJSON, err)
	}
	var fields map[string]any
	_ = json.Unmarshal(rawJSON, &fields)
	if len(fields) != 23 {
		t.Fatalf("expected exact 23 JSON fields, got %d", len(fields))
	}

	s4, s6 := ComputeSlots(m)
	// ens192-v4 uuid (019e9ace...) < eth0-v4 uuid (019e9af0...)
	if s4["ens192-v4"] != "a" || s4["eth0-v4"] != "b" || s6["ens192-v6"] != "a" {
		t.Fatalf("unexpected slots: s4=%v s6=%v", s4, s6)
	}
}
