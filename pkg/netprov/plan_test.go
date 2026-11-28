package netprov

import (
	"testing"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func TestBuildDesiredStateAndCleanup(t *testing.T) {
	lo4, lo6 := servers.ComputeLoopbacks(1)
	localSrv := servers.Server{
		ID: 1, SRVID: "001", UUID: ini.NewUUIDv7(),
		CRID: "10c0ffeec0ffeec0ffeec0ffeec0ffee", Status: "on", Role: "core",
		Lo4: lo4, Lo6: lo6,
	}

	vlA := vlinks.VLink{
		Name: "eth0-v4", UUID: "019e9af0-1000-7000-8000-000000000001", Status: "on",
		Type: "wan4", Network: "internet", Direction: "both", Group: "eth0",
		Interface: "eth0", MTU: 1500, Local: "198.18.1.3/27", Bind: "198.18.1.3",
		Endpoint: "198.18.1.3", Protocols: "all",
	}

	privA, pubA, _ := tunnels.GenerateWireGuardKeyPair()
	privB, pubB, _ := tunnels.GenerateWireGuardKeyPair()
	psk, _ := tunnels.GenerateWireGuardPSK()

	wgINI := `uuid=019e9b40-1000-7a11-8b22-001122334455
tunnel_id=1
keepalive=25
a_crid=10c0ffeec0ffeec0ffeec0ffeec0ffee
a_vlink=eth0-v4
a_vlink_uuid=019e9af0-1000-7000-8000-000000000001
a_vlink_type=wan4
a_group=eth0
a_interface=eth0
a_local=198.18.1.3/27
a_port=51820
b_crid=50c0ffeec0ffeec0ffeec0ffeec0ffee
b_vlink=eth0-v4
b_vlink_uuid=019e9af0-2000-7000-8000-000000000002
b_vlink_type=wan4
b_group=eth0
b_interface=eth0
b_local=198.18.2.78/28
b_port=51820
a_privkey=` + privA + `
a_pubkey=` + pubA + `
b_privkey=` + privB + `
b_pubkey=` + pubB + `
psk=` + psk + `
`
	wgTun, err := tunnels.ParseTunnel("wge-001a-002a.ini", "wge-001a-002a", []byte(wgINI), false, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Simula interface órfã wge-001a-009a e interfaces Docker que NÃO devem ser removidas
	existingKernel := []string{"lo", "eth0", "docker0", "br-net-public", "veth1234", "wge-001a-002a", "wge-001a-009a", "lan-001a-003a"}

	st := BuildDesiredState(
		localSrv,
		map[string]vlinks.VLink{"eth0-v4": vlA},
		map[string]tunnels.Tunnel{"wge-001a-002a": wgTun},
		existingKernel,
	)

	if st.Lo4CIDR != "169.254.252.1/32" || st.Lo6CIDR != "fd00:169:254:255::1/128" {
		t.Fatalf("unexpected loopbacks: %s / %s", st.Lo4CIDR, st.Lo6CIDR)
	}
	if len(st.Tunnels) != 1 || st.Tunnels[0].Name != "wge-001a-002a" {
		t.Fatalf("expected 1 desired tunnel, got %+v", st.Tunnels)
	}
	if st.Tunnels[0].WGPrivateKey != privA || st.Tunnels[0].WGPeerPubKey != pubB {
		t.Fatalf("unexpected oriented WireGuard keys")
	}
	if len(st.DeleteIfaces) != 1 || st.DeleteIfaces[0] != "wge-001a-009a" {
		t.Fatalf("expected only orphan wge-001a-009a scheduled for deletion, got %v", st.DeleteIfaces)
	}
}
