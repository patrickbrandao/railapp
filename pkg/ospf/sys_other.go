//go:build !linux

package ospf

import (
	"fmt"
	"net"
	"strconv"
)

// CheckClockSync stub fora de Linux (retorna não sincronizado, acionando symmetric-fallback determinístico).
func CheckClockSync() (synced bool, esterrorUs int64) {
	return false, 0
}

// ListUpInterfaces lista interfaces UP via net.Interfaces() fora de Linux.
func ListUpInterfaces() (map[string]bool, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ifaces))
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp != 0 {
			out[ifc.Name] = true
		}
	}
	return out, nil
}

// BindTunnelUDPSocket abre um socket UDP padrão fora de Linux (usado em testes locais no macOS).
func BindTunnelUDPSocket(_ string, family int, localIP string, port int) (*net.UDPConn, error) {
	network := "udp4"
	if family == 6 {
		network = "udp6"
	}
	uaddr, err := net.ResolveUDPAddr(network, net.JoinHostPort(localIP, strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("ResolveUDPAddr: %w", err)
	}
	return net.ListenUDP(network, uaddr)
}
