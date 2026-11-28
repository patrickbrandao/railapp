//go:build linux

package ospf

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// CheckClockSync consulta unix.Adjtimex no kernel Linux (§4.4):
// sincronizado quando (Status & STA_UNSYNC) == 0 e Esterror <= 50000 (50 ms).
func CheckClockSync() (synced bool, esterrorUs int64) {
	var tx unix.Timex
	if _, err := unix.Adjtimex(&tx); err != nil {
		return false, 0
	}
	esterrorUs = int64(tx.Esterror)
	if esterrorUs < 0 {
		esterrorUs = 0
	}
	synced = (tx.Status&unix.STA_UNSYNC) == 0 && tx.Esterror >= 0 && tx.Esterror <= 50000
	return synced, esterrorUs
}

// ListUpInterfaces retorna o conjunto de interfaces existentes e operacionalmente UP no kernel.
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

// BindTunnelUDPSocket abre um socket UDP vinculado estritamente à interface do túnel via SO_BINDTODEVICE
// e marcação DSCP 0 (Best-Effort) conforme specs/ospf.md §4.2.
func BindTunnelUDPSocket(ifaceName string, family int, localIP string, port int) (*net.UDPConn, error) {
	network := "udp4"
	if family == 6 {
		network = "udp6"
	}
	lc := net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var sockErr error
			err := c.Control(func(fd uintptr) {
				if ifaceName != "" {
					if e := unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, ifaceName); e != nil {
						sockErr = fmt.Errorf("SO_BINDTODEVICE(%s): %w", ifaceName, e)
						return
					}
				}
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
				if family == 6 {
					_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_TCLASS, 0)
				} else {
					_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_TOS, 0)
				}
			})
			if err != nil {
				return err
			}
			return sockErr
		},
	}
	addr := net.JoinHostPort(localIP, strconv.Itoa(port))
	pc, err := lc.ListenPacket(context.Background(), network, addr)
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, fmt.Errorf("unexpected PacketConn type %T", pc)
	}
	return uc, nil
}
