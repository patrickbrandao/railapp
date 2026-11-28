package ospf

const (
	// MinOperationalCost é o piso mínimo de custo OSPF (RFC 2328 não admite custo 0).
	MinOperationalCost uint16 = 1
	// MaxOperationalCost é o teto máximo para qualquer latência medida (>= 255.993 µs).
	MaxOperationalCost uint16 = 65534
	// MaxMetricCost (RFC 6987) é reservado exclusivamente para cold-start, perda total de sondas e overload.
	MaxMetricCost uint16 = 65535
)

// CostFromLatencyUs calcula o custo OSPF por aritmética inteira de 64 bits:
// clamp(floor(lat_us * 256 / 1000), 1, 65534) (specs/ospf.md §3.1).
func CostFromLatencyUs(latUs int64) uint16 {
	if latUs <= 0 {
		return MinOperationalCost
	}
	// Evita overflow em int64 para entradas extremas mantendo exatidão total acima de 255.993 µs.
	if latUs >= 1_000_000_000 {
		return MaxOperationalCost
	}
	raw := (latUs * 256) / 1000
	if raw < int64(MinOperationalCost) {
		return MinOperationalCost
	}
	if raw > int64(MaxOperationalCost) {
		return MaxOperationalCost
	}
	return uint16(raw)
}

// ShouldUpdateCost avalia a regra de histerese anti-flapping de specs/ospf.md §5.3:
// - Transições envolvendo 65535 (saída de cold-start/degraded ou entrada em 65535) aplicam imediatamente;
// - Demais variações exigem |new - current| >= max(hysteresisMin, floor(current * hysteresisPct / 100)).
func ShouldUpdateCost(currentCost, newCost uint16, hysteresisPct, hysteresisMin int) bool {
	if currentCost == newCost {
		return false
	}
	if currentCost == MaxMetricCost || newCost == MaxMetricCost {
		return true
	}
	var diff int64
	if newCost > currentCost {
		diff = int64(newCost - currentCost)
	} else {
		diff = int64(currentCost - newCost)
	}
	thresh := int64(hysteresisMin)
	if thresh < 0 {
		thresh = 0
	}
	if hysteresisPct > 0 {
		pct := (int64(currentCost) * int64(hysteresisPct)) / 100
		if pct > thresh {
			thresh = pct
		}
	}
	return diff >= thresh
}
