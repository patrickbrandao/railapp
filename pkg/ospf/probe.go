package ospf

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	ProbePacketSize = 72
	ProbeVersion    = 1

	MsgPing uint8 = 1
	MsgPong uint8 = 2
	MsgAck  uint8 = 3

	FlagInitClockSynced uint16 = 0x0001
	FlagRespClockSynced uint16 = 0x0002

	ModeUnmeasured        = "unmeasured"
	ModeOneWay            = "one-way"
	ModeSymmetricFallback = "symmetric-fallback"
	ModeDegraded          = "degraded"
)

var probeMagic = [4]byte{'R', 'O', 'S', 'P'}

var (
	ErrInvalidPacketSize = errors.New("probe packet size != 72 bytes")
	ErrInvalidMagic      = errors.New("probe packet magic != ROSP")
	ErrInvalidVersion    = errors.New("probe packet version != 1")
	ErrInvalidMsgType    = errors.New("probe packet invalid msg_type")
	ErrInvalidFlags      = errors.New("probe packet non-zero reserved flags")
	ErrTunnelUUIDMismatch = errors.New("probe packet tunnel_uuid mismatch")
	ErrInvalidTimestamps = errors.New("probe invalid monotonic timestamps")
)

// ProbePacket representa o datagrama binário fixo de 72 bytes em big-endian (specs/ospf.md §4.3).
type ProbePacket struct {
	Magic      [4]byte
	Version    uint8
	MsgType    uint8
	Flags      uint16
	CycleID    uint32
	Seq        uint32
	TunnelUUID [16]byte
	T1WallNs   int64
	T2WallNs   int64
	T3WallNs   int64
	T4WallNs   int64
	AuxMonoNs  int64 // PONG: proc_ns = T3_mono - T2_mono; ACK: RTT_mono líquido
}

// UUIDToBytes converte um UUID canônico de 36 caracteres nos 16 bytes binários RFC 9562.
func UUIDToBytes(uuidStr string) ([16]byte, error) {
	var out [16]byte
	clean := strings.ReplaceAll(strings.TrimSpace(uuidStr), "-", "")
	if len(clean) != 32 {
		return out, errors.New("invalid UUID length")
	}
	b, err := hex.DecodeString(clean)
	if err != nil || len(b) != 16 {
		return out, errors.New("invalid UUID hex")
	}
	copy(out[:], b)
	return out, nil
}

// Encode serializa p em exatamente 72 bytes big-endian.
func (p ProbePacket) Encode() [ProbePacketSize]byte {
	var buf [ProbePacketSize]byte
	magic := p.Magic
	if magic == ([4]byte{}) {
		magic = probeMagic
	}
	ver := p.Version
	if ver == 0 {
		ver = ProbeVersion
	}
	copy(buf[0:4], magic[:])
	buf[4] = ver
	buf[5] = p.MsgType
	binary.BigEndian.PutUint16(buf[6:8], p.Flags)
	binary.BigEndian.PutUint32(buf[8:12], p.CycleID)
	binary.BigEndian.PutUint32(buf[12:16], p.Seq)
	copy(buf[16:32], p.TunnelUUID[:])
	binary.BigEndian.PutUint64(buf[32:40], uint64(p.T1WallNs))
	binary.BigEndian.PutUint64(buf[40:48], uint64(p.T2WallNs))
	binary.BigEndian.PutUint64(buf[48:56], uint64(p.T3WallNs))
	binary.BigEndian.PutUint64(buf[56:64], uint64(p.T4WallNs))
	binary.BigEndian.PutUint64(buf[64:72], uint64(p.AuxMonoNs))
	return buf
}

// DecodeProbePacket valida estritamente o datagrama de 72 bytes e confere tunnel_uuid (§4.3).
func DecodeProbePacket(raw []byte, expectedTunnelUUID [16]byte) (ProbePacket, error) {
	if len(raw) != ProbePacketSize {
		return ProbePacket{}, ErrInvalidPacketSize
	}
	var p ProbePacket
	copy(p.Magic[:], raw[0:4])
	if p.Magic != probeMagic {
		return ProbePacket{}, ErrInvalidMagic
	}
	p.Version = raw[4]
	if p.Version != ProbeVersion {
		return ProbePacket{}, ErrInvalidVersion
	}
	p.MsgType = raw[5]
	if p.MsgType < MsgPing || p.MsgType > MsgAck {
		return ProbePacket{}, ErrInvalidMsgType
	}
	p.Flags = binary.BigEndian.Uint16(raw[6:8])
	if p.Flags&^(FlagInitClockSynced|FlagRespClockSynced) != 0 {
		return ProbePacket{}, ErrInvalidFlags
	}
	p.CycleID = binary.BigEndian.Uint32(raw[8:12])
	p.Seq = binary.BigEndian.Uint32(raw[12:16])
	copy(p.TunnelUUID[:], raw[16:32])
	if p.TunnelUUID != expectedTunnelUUID {
		return ProbePacket{}, ErrTunnelUUIDMismatch
	}
	p.T1WallNs = int64(binary.BigEndian.Uint64(raw[32:40]))
	p.T2WallNs = int64(binary.BigEndian.Uint64(raw[40:48]))
	p.T3WallNs = int64(binary.BigEndian.Uint64(raw[48:56]))
	p.T4WallNs = int64(binary.BigEndian.Uint64(raw[56:64]))
	p.AuxMonoNs = int64(binary.BigEndian.Uint64(raw[64:72]))
	return p, nil
}

// ComputeNetRTTMonoNs calcula RTT_mono líquido descontando proc_ns do respondedor (§4.3):
// rejeita amostras onde proc_ns < 0, total_mono <= 0 ou proc_ns > total_mono, aplicando piso de 1000 ns.
func ComputeNetRTTMonoNs(totalMonoNs, procMonoNs int64) (int64, error) {
	if totalMonoNs <= 0 || procMonoNs < 0 || procMonoNs > totalMonoNs {
		return 0, ErrInvalidTimestamps
	}
	rtt := totalMonoNs - procMonoNs
	if rtt < 1000 {
		rtt = 1000
	}
	return rtt, nil
}

// ProbeEval contém o resultado determinístico da separação unidirecional I->R e R->I (§4.4).
type ProbeEval struct {
	RTTUs  int64
	ItoRUs int64
	RtoIUs int64
	Mode   string // ModeOneWay ou ModeSymmetricFallback
}

// LocalSense orienta ProbeEval para a perspectiva local (isInitiator == true para quem enviou o PING,
// false para quem respondeu o PONG e recebeu o ACK).
func (e ProbeEval) LocalSense(isInitiator bool) (txUs, rxUs int64) {
	if isInitiator {
		return e.ItoRUs, e.RtoIUs
	}
	return e.RtoIUs, e.ItoRUs
}

// Evaluate3Way aplica exatamente a matemática de separação TX/RX e guarda de sanidade NTP de specs/ospf.md §4.4.
func Evaluate3Way(t1WallNs, t2WallNs, t3WallNs, t4WallNs, rttMonoNs int64, initSynced, respSynced bool) (ProbeEval, error) {
	if rttMonoNs <= 0 {
		return ProbeEval{}, ErrInvalidTimestamps
	}
	if rttMonoNs < 1000 {
		rttMonoNs = 1000
	}
	rttUs := rttMonoNs / 1000

	if initSynced && respSynced {
		deltaWall := (t2WallNs - t1WallNs) - (t4WallNs - t3WallNs)
		minFloorNs := int64(1000)
		if fivePct := rttMonoNs / 20; fivePct > minFloorNs {
			minFloorNs = fivePct
		}
		sumItoR := rttMonoNs + deltaWall
		sumRtoI := rttMonoNs - deltaWall
		if sumItoR >= 2*minFloorNs && sumRtoI >= 2*minFloorNs {
			candItoR := sumItoR / 2
			candRtoI := sumRtoI / 2
			if candItoR >= minFloorNs && candRtoI >= minFloorNs {
				return ProbeEval{
					RTTUs:  rttUs,
					ItoRUs: candItoR / 1000,
					RtoIUs: candRtoI / 1000,
					Mode:   ModeOneWay,
				}, nil
			}
		}
	}

	halfUs := rttMonoNs / 2000
	return ProbeEval{
		RTTUs:  rttUs,
		ItoRUs: halfUs,
		RtoIUs: halfUs,
		Mode:   ModeSymmetricFallback,
	}, nil
}
