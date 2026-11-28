package ospf

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

const (
	BurstSpacingDuration         = 100 * time.Millisecond
	ProbePacketTimeout           = 1000 * time.Millisecond
	PendingStateExpiration       = 2 * time.Second
	RoleBContingencyThreshold    = 22 * time.Second
	ResponderBurstFlushWindow    = 420 * time.Millisecond
)

// UDPSocketFactory permite injetar sockets customizados em testes unitários locais.
type UDPSocketFactory func(ifaceName string, family int, localIP string, port int) (*net.UDPConn, error)

// ClockSyncFunc informa se o relógio local está sincronizado via NTP/chrony.
type ClockSyncFunc func() (synced bool, esterrorUs int64)

type cycleSeqKey struct {
	cycleID uint32
	seq     uint32
}

type pendingInitEntry struct {
	t1Time    time.Time
	t1WallNs  int64
	expiresAt time.Time
}

type pendingRespEntry struct {
	t1WallNs  int64
	t2WallNs  int64
	t3WallNs  int64
	expiresAt time.Time
}

type pongResult struct {
	seq    uint32
	sample BurstSample
}

// socketHub compartilha um único net.UDPConn por tupla (iface, family, localIP, port)
// e despacha pacotes ROSP de 72 bytes pelo TunnelUUID de 16 bytes.
type socketHub struct {
	key      string
	conn     *net.UDPConn
	mu       sync.RWMutex
	handlers map[[16]byte]func(pkt ProbePacket, from *net.UDPAddr, recvAt time.Time)
	closed   atomic.Bool
}

type socketPool struct {
	mu      sync.Mutex
	factory UDPSocketFactory
	hubs    map[string]*socketHub
}

func newSocketPool(factory UDPSocketFactory) *socketPool {
	if factory == nil {
		factory = BindTunnelUDPSocket
	}
	return &socketPool{
		factory: factory,
		hubs:    make(map[string]*socketHub),
	}
}

func (sp *socketPool) acquire(
	ifaceName string,
	family int,
	localIP string,
	port int,
	tunUUID [16]byte,
	handler func(pkt ProbePacket, from *net.UDPAddr, recvAt time.Time),
) (*socketHub, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()

	key := fmt.Sprintf("%s|%d|%s|%d", ifaceName, family, localIP, port)
	hub, ok := sp.hubs[key]
	if !ok || hub.closed.Load() {
		conn, err := sp.factory(ifaceName, family, localIP, port)
		if err != nil {
			return nil, err
		}
		hub = &socketHub{
			key:      key,
			conn:     conn,
			handlers: make(map[[16]byte]func(pkt ProbePacket, from *net.UDPAddr, recvAt time.Time)),
		}
		sp.hubs[key] = hub
		go hub.readLoop()
	}

	hub.mu.Lock()
	hub.handlers[tunUUID] = handler
	hub.mu.Unlock()
	return hub, nil
}

func (sp *socketPool) release(hub *socketHub, tunUUID [16]byte) {
	if hub == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()

	hub.mu.Lock()
	delete(hub.handlers, tunUUID)
	empty := len(hub.handlers) == 0
	hub.mu.Unlock()

	if empty {
		hub.closed.Store(true)
		_ = hub.conn.Close()
		if sp.hubs[hub.key] == hub {
			delete(sp.hubs, hub.key)
		}
	}
}

func (sp *socketPool) closeAll() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for k, h := range sp.hubs {
		h.closed.Store(true)
		_ = h.conn.Close()
		delete(sp.hubs, k)
	}
}

func (h *socketHub) readLoop() {
	var buf [256]byte
	for {
		n, from, err := h.conn.ReadFromUDP(buf[:])
		recvAt := time.Now()
		if err != nil {
			if h.closed.Load() {
				return
			}
			continue
		}
		if n != ProbePacketSize {
			continue
		}
		var tunUUID [16]byte
		copy(tunUUID[:], buf[16:32])
		pkt, decErr := DecodeProbePacket(buf[:n], tunUUID)
		if decErr != nil {
			continue
		}
		h.mu.RLock()
		fn := h.handlers[tunUUID]
		h.mu.RUnlock()
		if fn != nil {
			fn(pkt, from, recvAt)
		}
	}
}

// TunnelProbeWorker executa as trocas 3-way (PING -> PONG -> ACK) de um único túnel elegível.
type TunnelProbeWorker struct {
	spec       EligibleTunnel
	RemotePort int // se 0, usa cfg.ProbePort (útil em testes locais com portas distintas em 127.0.0.1)
	tunUUID    [16]byte
	pool       *socketPool
	hub        *socketHub
	remoteUDP  *net.UDPAddr
	clockFn    ClockSyncFunc
	tracker    *TunnelTracker
	onCycle    func(tunName string, appliedCost uint16, changed bool)
	logf       func(string, ...any)

	mu            sync.Mutex
	cfg           Config
	cycleSeq      uint32
	pendingInit   map[cycleSeqKey]pendingInitEntry
	pendingResp   map[cycleSeqKey]pendingRespEntry
	activeCycleID uint32
	pongCh        chan pongResult

	// Agregação de ACKs recebidos quando este lado atua como respondedor (Ponta B)
	respBufCycleID uint32
	respBufSamples []BurstSample
	respFlushTimer *time.Timer
	lastPeerAckAt  time.Time

	cancel context.CancelFunc
	done   chan struct{}
}

func newTunnelProbeWorker(
	cfg Config,
	spec EligibleTunnel,
	remotePort int,
	pool *socketPool,
	clockFn ClockSyncFunc,
	onCycle func(tunName string, appliedCost uint16, changed bool),
	logf func(string, ...any),
) (*TunnelProbeWorker, error) {
	if clockFn == nil {
		clockFn = CheckClockSync
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	uBytes, err := UUIDToBytes(spec.TunnelUUID)
	if err != nil {
		return nil, err
	}
	network := "udp4"
	if spec.ProbeFamily == 6 {
		network = "udp6"
	}
	dstPort := cfg.ProbePort
	if remotePort > 0 {
		dstPort = remotePort
	}
	remUDP, err := net.ResolveUDPAddr(network, net.JoinHostPort(spec.RemoteIP, strconv.Itoa(dstPort)))
	if err != nil {
		return nil, fmt.Errorf("resolve remote probe addr %s:%d: %w", spec.RemoteIP, dstPort, err)
	}

	w := &TunnelProbeWorker{
		spec:          spec,
		RemotePort:    remotePort,
		tunUUID:       uBytes,
		pool:          pool,
		remoteUDP:     remUDP,
		clockFn:       clockFn,
		tracker:       NewTunnelTracker(cfg.ProbeWindow, cfg.ProbeBestK, cfg.HysteresisPct, cfg.HysteresisMin),
		onCycle:       onCycle,
		logf:          logf,
		cfg:           cfg,
		pendingInit:   make(map[cycleSeqKey]pendingInitEntry),
		pendingResp:   make(map[cycleSeqKey]pendingRespEntry),
		lastPeerAckAt: time.Now(),
		done:          make(chan struct{}),
	}

	hub, err := pool.acquire(spec.IfaceName, spec.ProbeFamily, spec.LocalIP, cfg.ProbePort, uBytes, w.handlePacket)
	if err != nil {
		return nil, err
	}
	w.hub = hub

	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	go w.runLoop(ctx)
	return w, nil
}

func (w *TunnelProbeWorker) Stop() {
	if w.cancel != nil {
		w.cancel()
	}
	<-w.done
	w.mu.Lock()
	if w.respFlushTimer != nil {
		w.respFlushTimer.Stop()
	}
	w.mu.Unlock()
	w.pool.release(w.hub, w.tunUUID)
}

func (w *TunnelProbeWorker) UpdateConfigAndSpec(cfg Config, spec EligibleTunnel) (uint16, bool) {
	w.mu.Lock()
	w.cfg = cfg
	w.spec = spec
	w.tracker.UpdateParams(cfg.ProbeWindow, cfg.ProbeBestK, cfg.HysteresisPct, cfg.HysteresisMin)
	cost, ch := w.tracker.SetOverload(cfg.Overload)
	w.mu.Unlock()
	return cost, ch
}

func (w *TunnelProbeWorker) Snapshot() TunnelRuntimeState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tracker.Snapshot(w.spec.Name, w.spec.PeerSRVID, w.spec.Role, w.spec.OSPFv2, w.spec.OSPFv3, w.spec.NetworkType)
}

func (w *TunnelProbeWorker) AppliedCost() uint16 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tracker.appliedCost
}

func (w *TunnelProbeWorker) matchesSocketBinding(cfg Config, spec EligibleTunnel) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spec.IfaceName == spec.IfaceName &&
		w.spec.ProbeFamily == spec.ProbeFamily &&
		w.spec.LocalIP == spec.LocalIP &&
		w.spec.RemoteIP == spec.RemoteIP &&
		w.spec.TunnelUUID == spec.TunnelUUID &&
		w.cfg.ProbePort == cfg.ProbePort
}

func (w *TunnelProbeWorker) pruneExpiredLocked(now time.Time) {
	for k, v := range w.pendingInit {
		if now.After(v.expiresAt) {
			delete(w.pendingInit, k)
		}
	}
	for k, v := range w.pendingResp {
		if now.After(v.expiresAt) {
			delete(w.pendingResp, k)
		}
	}
}

func (w *TunnelProbeWorker) handlePacket(pkt ProbePacket, from *net.UDPAddr, recvAt time.Time) {
	switch pkt.MsgType {
	case MsgPing:
		synced, _ := w.clockFn()
		flags := pkt.Flags & FlagInitClockSynced
		if synced {
			flags |= FlagRespClockSynced
		}
		tSend := time.Now()
		procNs := tSend.Sub(recvAt).Nanoseconds()
		if procNs < 0 {
			procNs = 0
		}
		pong := ProbePacket{
			MsgType:    MsgPong,
			Flags:      flags,
			CycleID:    pkt.CycleID,
			Seq:        pkt.Seq,
			TunnelUUID: w.tunUUID,
			T1WallNs:   pkt.T1WallNs,
			T2WallNs:   recvAt.UnixNano(),
			T3WallNs:   tSend.UnixNano(),
			AuxMonoNs:  procNs,
		}
		wire := pong.Encode()
		dst := w.remoteUDP
		if from != nil {
			dst = from
		}
		_, _ = w.hub.conn.WriteToUDP(wire[:], dst)

		w.mu.Lock()
		w.pruneExpiredLocked(tSend)
		w.pendingResp[cycleSeqKey{cycleID: pkt.CycleID, seq: pkt.Seq}] = pendingRespEntry{
			t1WallNs:  pkt.T1WallNs,
			t2WallNs:  pong.T2WallNs,
			t3WallNs:  pong.T3WallNs,
			expiresAt: tSend.Add(PendingStateExpiration),
		}
		w.mu.Unlock()

	case MsgPong:
		w.mu.Lock()
		w.pruneExpiredLocked(recvAt)
		key := cycleSeqKey{cycleID: pkt.CycleID, seq: pkt.Seq}
		ent, ok := w.pendingInit[key]
		if ok {
			delete(w.pendingInit, key)
		}
		activeCh := w.pongCh
		activeCID := w.activeCycleID
		w.mu.Unlock()

		if !ok || recvAt.After(ent.expiresAt) || pkt.T1WallNs != ent.t1WallNs {
			return
		}
		totalMonoNs := recvAt.Sub(ent.t1Time).Nanoseconds()
		rttMonoNs, err := ComputeNetRTTMonoNs(totalMonoNs, pkt.AuxMonoNs)
		if err != nil {
			return
		}
		t4WallNs := recvAt.UnixNano()
		initSynced := (pkt.Flags & FlagInitClockSynced) != 0
		respSynced := (pkt.Flags & FlagRespClockSynced) != 0
		ev, err := Evaluate3Way(pkt.T1WallNs, pkt.T2WallNs, pkt.T3WallNs, t4WallNs, rttMonoNs, initSynced, respSynced)
		if err != nil {
			return
		}

		ack := ProbePacket{
			MsgType:    MsgAck,
			Flags:      pkt.Flags,
			CycleID:    pkt.CycleID,
			Seq:        pkt.Seq,
			TunnelUUID: w.tunUUID,
			T1WallNs:   pkt.T1WallNs,
			T2WallNs:   pkt.T2WallNs,
			T3WallNs:   pkt.T3WallNs,
			T4WallNs:   t4WallNs,
			AuxMonoNs:  rttMonoNs,
		}
		wire := ack.Encode()
		dst := w.remoteUDP
		if from != nil {
			dst = from
		}
		_, _ = w.hub.conn.WriteToUDP(wire[:], dst)

		txUs, rxUs := ev.LocalSense(true)
		if activeCh != nil && pkt.CycleID == activeCID {
			select {
			case activeCh <- pongResult{
				seq:    pkt.Seq,
				sample: BurstSample{RTTUs: ev.RTTUs, TxUs: txUs, RxUs: rxUs, Mode: ev.Mode},
			}:
			default:
			}
		}

	case MsgAck:
		w.mu.Lock()
		w.pruneExpiredLocked(recvAt)
		key := cycleSeqKey{cycleID: pkt.CycleID, seq: pkt.Seq}
		ent, ok := w.pendingResp[key]
		if ok {
			delete(w.pendingResp, key)
		}
		if !ok || recvAt.After(ent.expiresAt) ||
			pkt.T1WallNs != ent.t1WallNs || pkt.T2WallNs != ent.t2WallNs || pkt.T3WallNs != ent.t3WallNs || pkt.AuxMonoNs <= 0 {
			w.mu.Unlock()
			return
		}

		initSynced := (pkt.Flags & FlagInitClockSynced) != 0
		respSynced := (pkt.Flags & FlagRespClockSynced) != 0
		ev, err := Evaluate3Way(pkt.T1WallNs, pkt.T2WallNs, pkt.T3WallNs, pkt.T4WallNs, pkt.AuxMonoNs, initSynced, respSynced)
		if err != nil {
			w.mu.Unlock()
			return
		}

		w.lastPeerAckAt = recvAt
		txUs, rxUs := ev.LocalSense(false)
		samp := BurstSample{RTTUs: ev.RTTUs, TxUs: txUs, RxUs: rxUs, Mode: ev.Mode}

		// Se o iniciador é o par remoto, consolida os ACKs desta micro-rajada em uma única entrada de ciclo.
		if w.respBufSamples != nil && w.respBufCycleID != pkt.CycleID {
			w.flushResponderBurstLocked(recvAt)
		}
		w.respBufCycleID = pkt.CycleID
		w.respBufSamples = append(w.respBufSamples, samp)
		wantBurst := w.cfg.ProbeBurst
		if len(w.respBufSamples) >= wantBurst {
			if w.respFlushTimer != nil {
				w.respFlushTimer.Stop()
			}
			cost, ch := w.flushResponderBurstLocked(recvAt)
			name := w.spec.Name
			w.mu.Unlock()
			if w.onCycle != nil {
				w.onCycle(name, cost, ch)
			}
			return
		}
		if w.respFlushTimer != nil {
			w.respFlushTimer.Stop()
		}
		expectedCID := pkt.CycleID
		w.respFlushTimer = time.AfterFunc(ResponderBurstFlushWindow, func() {
			w.mu.Lock()
			if len(w.respBufSamples) == 0 || w.respBufCycleID != expectedCID {
				w.mu.Unlock()
				return
			}
			cost, ch := w.flushResponderBurstLocked(time.Now())
			name := w.spec.Name
			w.mu.Unlock()
			if w.onCycle != nil {
				w.onCycle(name, cost, ch)
			}
		})
		w.mu.Unlock()
	}
}

func (w *TunnelProbeWorker) flushResponderBurstLocked(now time.Time) (uint16, bool) {
	samples := w.respBufSamples
	w.respBufSamples = nil
	return w.tracker.RecordCycle(samples, now, w.cfg.Overload)
}

func (w *TunnelProbeWorker) executeInitiatorBurst(ctx context.Context) {
	w.mu.Lock()
	w.cycleSeq++
	cid := w.cycleSeq
	burstCount := w.cfg.ProbeBurst
	overload := w.cfg.Overload
	ch := make(chan pongResult, burstCount+2)
	w.activeCycleID = cid
	w.pongCh = ch
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		if w.activeCycleID == cid {
			w.pongCh = nil
		}
		w.mu.Unlock()
	}()

	var collected []BurstSample
	lastSentAt := time.Now()

	for seq := 0; seq < burstCount; seq++ {
		if seq > 0 {
			timer := time.NewTimer(BurstSpacingDuration)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case res := <-ch:
				collected = append(collected, res.sample)
				// Continua aguardando o restante do espaçamento
				<-timer.C
			case <-timer.C:
			}
		}

		synced, _ := w.clockFn()
		var flags uint16
		if synced {
			flags |= FlagInitClockSynced
		}
		t1 := time.Now()
		lastSentAt = t1
		t1Wall := t1.UnixNano()

		w.mu.Lock()
		w.pruneExpiredLocked(t1)
		w.pendingInit[cycleSeqKey{cycleID: cid, seq: uint32(seq)}] = pendingInitEntry{
			t1Time:    t1,
			t1WallNs:  t1Wall,
			expiresAt: t1.Add(PendingStateExpiration),
		}
		w.mu.Unlock()

		ping := ProbePacket{
			MsgType:    MsgPing,
			Flags:      flags,
			CycleID:    cid,
			Seq:        uint32(seq),
			TunnelUUID: w.tunUUID,
			T1WallNs:   t1Wall,
		}
		wire := ping.Encode()
		_, _ = w.hub.conn.WriteToUDP(wire[:], w.remoteUDP)
	}

	// Coleta respostas até completar burstCount ou atingir timeout de 1000ms após o último PING enviado (§5.1 item 2).
	deadline := lastSentAt.Add(ProbePacketTimeout)
	for len(collected) < burstCount {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		timer := time.NewTimer(rem)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case res := <-ch:
			timer.Stop()
			collected = append(collected, res.sample)
		case <-timer.C:
			rem = 0
		}
		if rem <= 0 {
			break
		}
	}

	now := time.Now()
	w.mu.Lock()
	cost, changed := w.tracker.RecordCycle(collected, now, overload)
	name := w.spec.Name
	w.mu.Unlock()

	if w.onCycle != nil {
		w.onCycle(name, cost, changed)
	}
}

func (w *TunnelProbeWorker) runLoop(ctx context.Context) {
	defer close(w.done)

	// Disparo inicial com jitter aleatório de 500ms..1500ms por túnel (§5.1 item 1)
	jitter := time.Duration(500+rand.IntN(1001)) * time.Millisecond
	initTimer := time.NewTimer(jitter)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-initTimer.C:
	}

	w.mu.Lock()
	role := w.spec.Role
	intervalSec := w.cfg.ProbeInterval
	w.mu.Unlock()

	if role == "a" {
		w.executeInitiatorBurst(ctx)
	}

	if intervalSec < 1 {
		intervalSec = 15
	}
	ticker := time.NewTicker(time.Duration(intervalSec) * time.Second)
	defer ticker.Stop()

	// Na Ponta B, verifica contingência a cada 2s para reagir prontamente após 22s sem ACK da Ponta A (§4.3 item 2).
	var bCheckTicker *time.Ticker
	var bCheckCh <-chan time.Time
	var lastBContingencyProbe time.Time
	if role == "b" {
		bCheckTicker = time.NewTicker(2 * time.Second)
		bCheckCh = bCheckTicker.C
		defer bCheckTicker.Stop()
	}

	curInterval := intervalSec
	for {
		select {
		case <-ctx.Done():
			return

		case <-ticker.C:
			w.mu.Lock()
			newInt := w.cfg.ProbeInterval
			r := w.spec.Role
			w.mu.Unlock()
			if newInt >= 1 && newInt != curInterval {
				curInterval = newInt
				ticker.Reset(time.Duration(curInterval) * time.Second)
			}
			if r == "a" {
				w.executeInitiatorBurst(ctx)
			}

		case now := <-bCheckCh:
			w.mu.Lock()
			sinceAck := now.Sub(w.lastPeerAckAt)
			pInt := time.Duration(w.cfg.ProbeInterval) * time.Second
			w.mu.Unlock()
			if sinceAck > RoleBContingencyThreshold && (lastBContingencyProbe.IsZero() || now.Sub(lastBContingencyProbe) >= pInt) {
				lastBContingencyProbe = now
				w.executeInitiatorBurst(ctx)
			}
		}
	}
}

// Daemon coordena todo o ciclo do railapp-ospf: leitura de manifestos, sondas UDP 3-way,
// sysctl, nftables MSS clamp, controlador FRR e publicação de /run/railapp/ospf-state.json.
type Daemon struct {
	EtcDir        string
	MachineIDPath string
	StatePath     string
	SysctlPath    string
	Logf          func(string, ...any)

	dns     *CachedDNSResolver
	pool    *socketPool
	frr     *FRRController
	nft     *NFTManager
	mu      sync.Mutex
	workers map[string]*TunnelProbeWorker

	cfg        Config
	localSrv   servers.Server
	policySet  PolicySet
	eligList   []EligibleTunnel
	lastIfaces []FRRInterfaceConfig

	reconcileCh chan struct{}
	costDirtyCh chan struct{}
}

func NewDaemon(etcDir, machineIDPath, statePath string, logf func(string, ...any)) *Daemon {
	if etcDir == "" {
		etcDir = "/etc/railapp"
	}
	if machineIDPath == "" {
		machineIDPath = servers.DefaultMachineIDPath
	}
	if statePath == "" {
		statePath = DefaultStatePath
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Daemon{
		EtcDir:        etcDir,
		MachineIDPath: machineIDPath,
		StatePath:     statePath,
		SysctlPath:    DefaultSysctlConfPath,
		Logf:          logf,
		dns:           NewCachedDNSResolver(),
		pool:          newSocketPool(nil),
		frr:           NewFRRController(),
		nft:           &NFTManager{},
		workers:       make(map[string]*TunnelProbeWorker),
		reconcileCh:   make(chan struct{}, 1),
		costDirtyCh:   make(chan struct{}, 1),
	}
}

// TriggerReconcile dispara reconciliação imediata (ex.: ao receber SIGHUP).
func (d *Daemon) TriggerReconcile() {
	select {
	case d.reconcileCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) onWorkerCycle(_ string, _ uint16, changed bool) {
	if changed {
		select {
		case d.costDirtyCh <- struct{}{}:
		default:
		}
	} else {
		// Atualiza /run/railapp/ospf-state.json a cada ciclo mesmo quando a histerese manteve applied_cost
		d.mu.Lock()
		d.writeStateLocked()
		d.mu.Unlock()
	}
}

// Run executa o loop principal do railapp-ospf até o cancelamento de ctx (SIGINT/SIGTERM).
func (d *Daemon) Run(ctx context.Context, pollInterval time.Duration) {
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	d.ReconcileOnce()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			d.shutdownGracefully()
			return
		case <-d.reconcileCh:
			d.ReconcileOnce()
		case <-d.costDirtyCh:
			// Agrupa atualizações de múltiplos túneis em janela curta de 50ms
			select {
			case <-ctx.Done():
				d.shutdownGracefully()
				return
			case <-time.After(50 * time.Millisecond):
			}
			d.applyDynamicCosts()
		case <-ticker.C:
			d.ReconcileOnce()
		}
	}
}

func (d *Daemon) shutdownGracefully() {
	d.mu.Lock()
	cfg := d.cfg
	ifaces := append([]FRRInterfaceConfig(nil), d.lastIfaces...)
	var toStop []*TunnelProbeWorker
	for k, w := range d.workers {
		toStop = append(toStop, w)
		delete(d.workers, k)
	}
	d.mu.Unlock()

	for _, w := range toStop {
		w.Stop()
	}
	d.pool.closeAll()
	if cfg.Status == "on" {
		d.frr.GracefulDrain(cfg, ifaces, d.Logf)
	}
}

// ReconcileOnce recarrega os manifestos locais, reconcilia workers de sonda, sysctls, nftables, FRR e ospf-state.json.
func (d *Daemon) ReconcileOnce() {
	warnINI := func(file string, line int, key, msg string) {
		d.Logf("WARN %s:%d [%s] %s", file, line, key, msg)
	}

	cfg, err := LoadConfig(filepath.Join(d.EtcDir, "ospf.ini"), warnINI)
	if err != nil {
		d.Logf("load ospf.ini error: %v", err)
		return
	}
	localSrv, err := servers.LoadLocalServer(filepath.Join(d.EtcDir, "server.ini"), d.MachineIDPath, false, nil)
	if err != nil {
		d.Logf("load server.ini error: %v", err)
		return
	}
	allSrvs, _ := servers.LoadServersDir(filepath.Join(d.EtcDir, "servers"), nil)
	if localSrv.SRVID != "" {
		if _, ok := allSrvs[localSrv.SRVID]; !ok {
			allSrvs[localSrv.SRVID] = localSrv
		}
	}
	localVLs, _ := vlinks.LoadVLinksDir(filepath.Join(d.EtcDir, "vlinks"), false, nil)
	allTuns, _ := tunnels.LoadTunnelsDir(filepath.Join(d.EtcDir, "tunnels"), false, nil)

	upIfaces, _ := ListUpInterfaces()
	ps := BuildPolicySet(localSrv, allSrvs, localVLs, allTuns, d.dns.Resolve, d.Logf)
	elig := SelectEligibleTunnels(cfg, localSrv, allSrvs, localVLs, allTuns, ps, upIfaces)

	d.mu.Lock()
	defer d.mu.Unlock()

	d.cfg = cfg
	d.localSrv = localSrv
	d.policySet = ps
	d.eligList = elig

	// 1. Reconcilia workers de sonda 3-way
	wanted := make(map[string]EligibleTunnel, len(elig))
	for _, et := range elig {
		wanted[et.Name] = et
	}
	for name, w := range d.workers {
		spec, keep := wanted[name]
		if !keep || !w.matchesSocketBinding(cfg, spec) {
			delete(d.workers, name)
			// Para fora do lock se necessário? Stop aguarda goroutine local rápida; seguro pois onCycle só usa select non-blocking!
			go w.Stop()
		} else {
			_, _ = w.UpdateConfigAndSpec(cfg, spec)
		}
	}
	for _, et := range elig {
		if _, exists := d.workers[et.Name]; !exists {
			w, wErr := newTunnelProbeWorker(cfg, et, 0, d.pool, CheckClockSync, d.onWorkerCycle, d.Logf)
			if wErr != nil {
				d.Logf("probe worker start %s (%s) warning: %v", et.Name, et.IfaceName, wErr)
				continue
			}
			d.workers[et.Name] = w
		}
	}

	// 2. Coleta custos vigentes e renderiza configuração estrutural + efetiva do FRR
	costs := make(map[string]uint16, len(d.workers))
	var ifNames []string
	for _, et := range elig {
		ifNames = append(ifNames, et.IfaceName)
		if w, ok := d.workers[et.Name]; ok {
			costs[et.Name] = w.AppliedCost()
		} else {
			costs[et.Name] = MaxMetricCost
		}
	}

	if cfg.Status == "on" {
		if sErr := ReconcileSysctls(d.SysctlPath, ifNames, d.Logf); sErr != nil {
			d.Logf("sysctl reconcile warning: %v", sErr)
		}
	}
	if nErr := d.nft.Reconcile(cfg.Status == "on" && cfg.MSSClamp, d.Logf); nErr != nil {
		d.Logf("nftables reconcile warning: %v", nErr)
	}

	neutralIfaces := BuildFRRInterfaces(cfg, elig, nil) // custos neutros 65535 para chave estrutural pura
	structuralKey := RenderFRRConf(cfg, localSrv, ps, neutralIfaces)

	effectiveIfaces := BuildFRRInterfaces(cfg, elig, costs)
	fullConf := RenderFRRConf(cfg, localSrv, ps, effectiveIfaces)

	reloaded, fErr := d.frr.ReconcileStructural(structuralKey, fullConf, d.Logf)
	if fErr != nil {
		d.Logf("FRR structural reconcile error: %v", fErr)
	} else {
		if reloaded {
			d.lastIfaces = effectiveIfaces
		} else {
			// Confere se algum custo individual mudou (ex.: overload ligado/desligado)
			changed := diffFRRInterfaceCosts(d.lastIfaces, effectiveIfaces)
			if len(changed) > 0 {
				if cErr := d.frr.ApplySurgicalCosts(cfg, changed, fullConf, d.Logf); cErr != nil {
					d.Logf("FRR surgical cost error: %v", cErr)
				} else {
					d.lastIfaces = effectiveIfaces
				}
			}
		}
	}

	d.writeStateLocked()
}

func (d *Daemon) applyDynamicCosts() {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cfg.Status != "on" {
		d.writeStateLocked()
		return
	}
	costs := make(map[string]uint16, len(d.workers))
	for _, et := range d.eligList {
		if w, ok := d.workers[et.Name]; ok {
			costs[et.Name] = w.AppliedCost()
		} else {
			costs[et.Name] = MaxMetricCost
		}
	}
	effectiveIfaces := BuildFRRInterfaces(d.cfg, d.eligList, costs)
	changed := diffFRRInterfaceCosts(d.lastIfaces, effectiveIfaces)
	if len(changed) > 0 {
		fullConf := RenderFRRConf(d.cfg, d.localSrv, d.policySet, effectiveIfaces)
		if err := d.frr.ApplySurgicalCosts(d.cfg, changed, fullConf, d.Logf); err != nil {
			d.Logf("surgical cost update error: %v", err)
		} else {
			d.lastIfaces = effectiveIfaces
		}
	}
	d.writeStateLocked()
}

func diffFRRInterfaceCosts(prev, next []FRRInterfaceConfig) []FRRInterfaceConfig {
	prevMap := make(map[string]uint16, len(prev))
	for _, ic := range prev {
		prevMap[ic.IfaceName] = ic.Cost
	}
	var out []FRRInterfaceConfig
	for _, ic := range next {
		if old, ok := prevMap[ic.IfaceName]; !ok || old != ic.Cost {
			out = append(out, ic)
		}
	}
	return out
}

func (d *Daemon) writeStateLocked() {
	synced, esterrorUs := CheckClockSync()
	tunStates := make(map[string]TunnelRuntimeState, len(d.eligList))
	var names []string
	for _, et := range d.eligList {
		names = append(names, et.Name)
	}
	sort.Strings(names)
	for _, name := range names {
		if w, ok := d.workers[name]; ok {
			tunStates[name] = w.Snapshot()
		}
	}

	st := RuntimeState{
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
		SRVID:            d.localSrv.SRVID,
		RouterID:         d.localSrv.Lo4,
		ClockSynced:      synced,
		ClockEsterrorUs:  esterrorUs,
		OSPFv2Enabled:    d.cfg.Status == "on" && d.cfg.OSPFv2,
		OSPFv3Enabled:    d.cfg.Status == "on" && d.cfg.OSPFv3,
		BFDEnabled:       d.cfg.Status == "on" && d.cfg.BFD,
		Overload:         d.cfg.Overload,
		ForbiddenV4Count: len(d.policySet.ForbiddenV4),
		ForbiddenV6Count: len(d.policySet.ForbiddenV6),
		Tunnels:          tunStates,
	}
	if err := WriteRuntimeState(d.StatePath, st); err != nil {
		d.Logf("write %s warning: %v", d.StatePath, err)
	}
}
