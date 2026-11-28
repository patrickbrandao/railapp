package ospf

import (
	"sort"
	"time"
)

// BurstSample representa uma única troca 3-way válida dentro de uma micro-rajada.
type BurstSample struct {
	RTTUs int64
	TxUs  int64
	RxUs  int64
	Mode  string // ModeOneWay ou ModeSymmetricFallback
}

// ConsolidateBurst seleciona a menor latência de cada sentido dentre as amostras válidas do ciclo (§5.1 item 3).
func ConsolidateBurst(samples []BurstSample) (BurstSample, bool) {
	if len(samples) == 0 {
		return BurstSample{}, false
	}
	best := samples[0]
	for _, s := range samples[1:] {
		if s.RTTUs < best.RTTUs {
			best.RTTUs = s.RTTUs
		}
		if s.TxUs < best.TxUs {
			best.TxUs = s.TxUs
			best.Mode = s.Mode
		}
		if s.RxUs < best.RxUs {
			best.RxUs = s.RxUs
		}
	}
	return best, true
}

// TunnelRuntimeState corresponde exatamente ao objeto por túnel em /run/railapp/ospf-state.json (§11.2, sem null).
type TunnelRuntimeState struct {
	Name                string `json:"name"`
	PeerSRVID           string `json:"peer_srvid"`
	Role                string `json:"role"`
	OSPFv2              bool   `json:"ospfv2"`
	OSPFv3              bool   `json:"ospfv3"`
	NetworkType         string `json:"network_type"`
	Mode                string `json:"mode"`
	SamplesCount        int    `json:"samples_count"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	RTTMinUs            int64  `json:"rtt_min_us"`
	TxBestAvgUs         int64  `json:"tx_best_avg_us"`
	RxBestAvgUs         int64  `json:"rx_best_avg_us"`
	CalculatedCost      uint16 `json:"calculated_cost"`
	AppliedCost         uint16 `json:"applied_cost"`
	LastProbeAt         string `json:"last_probe_at"`
}

// RuntimeState corresponde exatamente à raiz de /run/railapp/ospf-state.json (§11.2, sem null).
type RuntimeState struct {
	UpdatedAt        string                        `json:"updated_at"`
	SRVID            string                        `json:"srvid"`
	RouterID         string                        `json:"router_id"`
	ClockSynced      bool                          `json:"clock_synced"`
	ClockEsterrorUs  int64                         `json:"clock_esterror_us"`
	OSPFv2Enabled    bool                          `json:"ospfv2_enabled"`
	OSPFv3Enabled    bool                          `json:"ospfv3_enabled"`
	BFDEnabled       bool                          `json:"bfd_enabled"`
	Overload         bool                          `json:"overload"`
	ForbiddenV4Count int                           `json:"forbidden_v4_count"`
	ForbiddenV6Count int                           `json:"forbidden_v6_count"`
	Tunnels          map[string]TunnelRuntimeState `json:"tunnels"`
}

// TunnelTracker gerencia o buffer circular de W ciclos, média das K menores latências e histerese (§5.2 e §5.3).
type TunnelTracker struct {
	windowSize          int
	bestK               int
	hysteresisPct       int
	hysteresisMin       int
	samples             []BurstSample // circular / FIFO até windowSize
	consecutiveFailures int
	mode                string
	rttMinUs            int64
	txBestAvgUs         int64
	rxBestAvgUs         int64
	calculatedCost      uint16
	appliedCost         uint16
	lastProbeAt         string
}

// NewTunnelTracker cria um rastreador iniciando em cold-start (65535, mode="unmeasured").
func NewTunnelTracker(windowSize, bestK, hysteresisPct, hysteresisMin int) *TunnelTracker {
	if windowSize < 1 {
		windowSize = 8
	}
	if bestK < 1 {
		bestK = 1
	}
	if bestK > windowSize {
		bestK = windowSize
	}
	return &TunnelTracker{
		windowSize:     windowSize,
		bestK:          bestK,
		hysteresisPct:  hysteresisPct,
		hysteresisMin:  hysteresisMin,
		mode:           ModeUnmeasured,
		calculatedCost: MaxMetricCost,
		appliedCost:    MaxMetricCost,
	}
}

// UpdateParams atualiza parâmetros de janela/histerese após releitura de ospf.ini sem perder amostras.
func (tr *TunnelTracker) UpdateParams(windowSize, bestK, hysteresisPct, hysteresisMin int) {
	if windowSize < 1 {
		windowSize = 8
	}
	if bestK < 1 {
		bestK = 1
	}
	if bestK > windowSize {
		bestK = windowSize
	}
	tr.windowSize = windowSize
	tr.bestK = bestK
	tr.hysteresisPct = hysteresisPct
	tr.hysteresisMin = hysteresisMin
	if len(tr.samples) > windowSize {
		tr.samples = append([]BurstSample(nil), tr.samples[len(tr.samples)-windowSize:]...)
	}
}

// RecordCycle consolida as amostras de um ciclo de 15s (vazio = ciclo falho) e retorna (appliedCost, changed).
func (tr *TunnelTracker) RecordCycle(burst []BurstSample, now time.Time, overload bool) (uint16, bool) {
	sample, ok := ConsolidateBurst(burst)
	if !ok {
		tr.consecutiveFailures++
		if tr.consecutiveFailures >= 2 {
			tr.samples = nil
			tr.mode = ModeDegraded
			tr.rttMinUs = 0
			tr.txBestAvgUs = 0
			tr.rxBestAvgUs = 0
			tr.calculatedCost = MaxMetricCost
			prev := tr.appliedCost
			tr.appliedCost = MaxMetricCost
			return tr.appliedCost, prev != MaxMetricCost
		}
		if overload && tr.appliedCost != MaxMetricCost {
			tr.appliedCost = MaxMetricCost
			return tr.appliedCost, true
		}
		return tr.appliedCost, false
	}

	tr.consecutiveFailures = 0
	tr.lastProbeAt = now.UTC().Format(time.RFC3339)
	tr.mode = sample.Mode

	if len(tr.samples) >= tr.windowSize {
		copy(tr.samples, tr.samples[1:])
		tr.samples[len(tr.samples)-1] = sample
	} else {
		tr.samples = append(tr.samples, sample)
	}

	n := len(tr.samples)
	txVals := make([]int64, n)
	rxVals := make([]int64, n)
	minRTT := tr.samples[0].RTTUs
	for i, s := range tr.samples {
		txVals[i] = s.TxUs
		rxVals[i] = s.RxUs
		if s.RTTUs < minRTT {
			minRTT = s.RTTUs
		}
	}
	sort.Slice(txVals, func(i, j int) bool { return txVals[i] < txVals[j] })
	sort.Slice(rxVals, func(i, j int) bool { return rxVals[i] < rxVals[j] })

	k := tr.bestK
	if n < k {
		k = n
	}
	var sumTx, sumRx int64
	for i := 0; i < k; i++ {
		sumTx += txVals[i]
		sumRx += rxVals[i]
	}
	tr.rttMinUs = minRTT
	tr.txBestAvgUs = sumTx / int64(k)
	tr.rxBestAvgUs = sumRx / int64(k)
	tr.calculatedCost = CostFromLatencyUs(tr.txBestAvgUs)

	if overload {
		prev := tr.appliedCost
		tr.appliedCost = MaxMetricCost
		return tr.appliedCost, prev != MaxMetricCost
	}

	if ShouldUpdateCost(tr.appliedCost, tr.calculatedCost, tr.hysteresisPct, tr.hysteresisMin) {
		tr.appliedCost = tr.calculatedCost
		return tr.appliedCost, true
	}
	return tr.appliedCost, false
}

// SetOverload aplica ou retira modo overload imediatamente preservando o histórico da janela.
func (tr *TunnelTracker) SetOverload(overload bool) (uint16, bool) {
	if overload {
		if tr.appliedCost != MaxMetricCost {
			tr.appliedCost = MaxMetricCost
			return tr.appliedCost, true
		}
		return tr.appliedCost, false
	}
	// Ao sair de overload: se há amostras válidas, restaura calculatedCost imediatamente (saindo de 65535).
	if len(tr.samples) > 0 && tr.appliedCost == MaxMetricCost && tr.calculatedCost != MaxMetricCost {
		tr.appliedCost = tr.calculatedCost
		return tr.appliedCost, true
	}
	return tr.appliedCost, false
}

// Snapshot constrói o estado imutável do túnel para serialização em ospf-state.json.
func (tr *TunnelTracker) Snapshot(name, peerSRVID, role string, ospfv2, ospfv3 bool, netType string) TunnelRuntimeState {
	return TunnelRuntimeState{
		Name:                name,
		PeerSRVID:           peerSRVID,
		Role:                role,
		OSPFv2:              ospfv2,
		OSPFv3:              ospfv3,
		NetworkType:         netType,
		Mode:                tr.mode,
		SamplesCount:        len(tr.samples),
		ConsecutiveFailures: tr.consecutiveFailures,
		RTTMinUs:            tr.rttMinUs,
		TxBestAvgUs:         tr.txBestAvgUs,
		RxBestAvgUs:         tr.rxBestAvgUs,
		CalculatedCost:      tr.calculatedCost,
		AppliedCost:         tr.appliedCost,
		LastProbeAt:         tr.lastProbeAt,
	}
}
