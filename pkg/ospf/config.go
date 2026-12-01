package ospf

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/patrickbrandao/railapp/pkg/ini"
)

const DefaultOSPFINIPath = "/etc/railapp/ospf.ini"

var knownOSPFKeys = map[string]bool{
	"status":         true,
	"ospfv2":         true,
	"ospfv3":         true,
	"bfd":            true,
	"overload":       true,
	"mss_clamp":      true,
	"probe_port":     true,
	"probe_interval": true,
	"probe_burst":    true,
	"probe_window":   true,
	"probe_best_k":   true,
	"hysteresis_pct": true,
	"hysteresis_min": true,
	"hello_interval": true,
	"dead_interval":  true,
	"bfd_tx_ms":      true,
	"bfd_rx_ms":      true,
	"bfd_mult":       true,
}

// Config representa exatamente os 18 campos de /etc/railapp/ospf.ini (specs/ospf.md §9.1, sem null).
type Config struct {
	Status        string `json:"status"`
	OSPFv2        bool   `json:"ospfv2"`
	OSPFv3        bool   `json:"ospfv3"`
	BFD           bool   `json:"bfd"`
	Overload      bool   `json:"overload"`
	MSSClamp      bool   `json:"mss_clamp"`
	ProbePort     int    `json:"probe_port"`
	ProbeInterval int    `json:"probe_interval"`
	ProbeBurst    int    `json:"probe_burst"`
	ProbeWindow   int    `json:"probe_window"`
	ProbeBestK    int    `json:"probe_best_k"`
	HysteresisPct int    `json:"hysteresis_pct"`
	HysteresisMin int    `json:"hysteresis_min"`
	HelloInterval int    `json:"hello_interval"`
	DeadInterval  int    `json:"dead_interval"`
	BFDTxMS       int    `json:"bfd_tx_ms"`
	BFDRxMS       int    `json:"bfd_rx_ms"`
	BFDMult       int    `json:"bfd_mult"`
}

// DefaultConfig retorna a configuração zero-config normativa (specs/ospf.md §9.1).
func DefaultConfig() Config {
	return Config{
		Status:        "on",
		OSPFv2:        true,
		OSPFv3:        true,
		BFD:           true,
		Overload:      false,
		MSSClamp:      true,
		ProbePort:     48101,
		ProbeInterval: 15,
		ProbeBurst:    3,
		ProbeWindow:   8,
		ProbeBestK:    3,
		HysteresisPct: 5,
		HysteresisMin: 4,
		HelloInterval: 5,
		DeadInterval:  20,
		BFDTxMS:       300,
		BFDRxMS:       300,
		BFDMult:       3,
	}
}

func resolveBool(doc *ini.Document, key string, def bool, warn ini.WarnFunc) bool {
	val := def
	for _, e := range doc.Values(key) {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			val = b
		} else if warn != nil {
			warn(doc.File, e.Line, key, fmt.Sprintf("invalid boolean %q; keeping %t", e.Value, val))
		}
	}
	return val
}

func resolveIntRange(doc *ini.Document, key string, minVal, maxVal, def int, warn ini.WarnFunc) int {
	val := def
	for _, e := range doc.Values(key) {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= minVal && n <= maxVal {
			val = n
		} else {
			val = def
			if warn != nil {
				warn(doc.File, e.Line, key, fmt.Sprintf("invalid %s %q (valid %d..%d); falling back to %d", key, e.Value, minVal, maxVal, def))
			}
		}
	}
	return val
}

// ParseConfig analisa o conteúdo de /etc/railapp/ospf.ini com tolerância a falhas linha a linha.
func ParseConfig(filename string, data []byte, warn ini.WarnFunc) Config {
	cfg := DefaultConfig()
	doc := ini.Parse(filename, data, warn)

	for _, e := range doc.Entries {
		if !knownOSPFKeys[e.Key] && warn != nil {
			warn(filename, e.Line, e.Key, "unknown ospf.ini variable ignored")
		}
	}

	for _, e := range doc.Values("status") {
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "on":
			cfg.Status = "on"
		case "off":
			cfg.Status = "off"
		default:
			cfg.Status = "on"
			if warn != nil {
				warn(filename, e.Line, "status", fmt.Sprintf("invalid status %q; falling back to on", e.Value))
			}
		}
	}

	cfg.OSPFv2 = resolveBool(doc, "ospfv2", true, warn)
	cfg.OSPFv3 = resolveBool(doc, "ospfv3", true, warn)
	cfg.BFD = resolveBool(doc, "bfd", true, warn)
	cfg.Overload = resolveBool(doc, "overload", false, warn)
	cfg.MSSClamp = resolveBool(doc, "mss_clamp", true, warn)

	for _, e := range doc.Values("probe_port") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= 1024 && n <= 65535 && n != 48100 {
			cfg.ProbePort = n
		} else {
			cfg.ProbePort = 48101
			if warn != nil {
				warn(filename, e.Line, "probe_port", fmt.Sprintf("invalid probe_port %q (valid 1024..65535 except 48100); falling back to 48101", e.Value))
			}
		}
	}

	cfg.ProbeInterval = resolveIntRange(doc, "probe_interval", 5, 300, 15, warn)
	cfg.ProbeBurst = resolveIntRange(doc, "probe_burst", 1, 10, 3, warn)
	cfg.ProbeWindow = resolveIntRange(doc, "probe_window", 1, 60, 8, warn)

	defBestK := 3
	if cfg.ProbeWindow < defBestK {
		defBestK = cfg.ProbeWindow
	}
	cfg.ProbeBestK = resolveIntRange(doc, "probe_best_k", 1, cfg.ProbeWindow, defBestK, warn)

	cfg.HysteresisPct = resolveIntRange(doc, "hysteresis_pct", 0, 50, 5, warn)
	cfg.HysteresisMin = resolveIntRange(doc, "hysteresis_min", 0, 1000, 4, warn)

	cfg.HelloInterval = resolveIntRange(doc, "hello_interval", 1, 60, 5, warn)

	defDead := 4 * cfg.HelloInterval
	cfg.DeadInterval = defDead
	for _, e := range doc.Values("dead_interval") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err != nil || n < 2 || n > 240 {
			cfg.DeadInterval = defDead
			if warn != nil {
				warn(filename, e.Line, "dead_interval", fmt.Sprintf("invalid dead_interval %q (valid 2..240); imposing %d", e.Value, defDead))
			}
			continue
		}
		if n <= cfg.HelloInterval {
			cfg.DeadInterval = 4 * cfg.HelloInterval
			if warn != nil {
				warn(filename, e.Line, "dead_interval", fmt.Sprintf("dead_interval %d <= hello_interval %d; imposing 4*hello_interval=%d", n, cfg.HelloInterval, cfg.DeadInterval))
			}
		} else {
			cfg.DeadInterval = n
		}
	}

	cfg.BFDTxMS = resolveIntRange(doc, "bfd_tx_ms", 50, 5000, 300, warn)
	cfg.BFDRxMS = resolveIntRange(doc, "bfd_rx_ms", 50, 5000, 300, warn)
	cfg.BFDMult = resolveIntRange(doc, "bfd_mult", 2, 20, 3, warn)

	return cfg
}

// LoadConfig lê /etc/railapp/ospf.ini; se o arquivo não existir, devolve DefaultConfig() sem erro (zero-config).
func LoadConfig(path string, warn ini.WarnFunc) (Config, error) {
	if path == "" {
		path = DefaultOSPFINIPath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), nil
		}
		return DefaultConfig(), err
	}
	return ParseConfig(path, data, warn), nil
}

// FormatINI serializa Config no formato sectionless canônico de /etc/railapp/ospf.ini.
func FormatINI(cfg Config) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "status = %s\n", cfg.Status)
	fmt.Fprintf(&b, "ospfv2 = %t\n", cfg.OSPFv2)
	fmt.Fprintf(&b, "ospfv3 = %t\n", cfg.OSPFv3)
	fmt.Fprintf(&b, "bfd = %t\n", cfg.BFD)
	fmt.Fprintf(&b, "overload = %t\n", cfg.Overload)
	fmt.Fprintf(&b, "mss_clamp = %t\n", cfg.MSSClamp)
	fmt.Fprintf(&b, "probe_port = %d\n", cfg.ProbePort)
	fmt.Fprintf(&b, "probe_interval = %d\n", cfg.ProbeInterval)
	fmt.Fprintf(&b, "probe_burst = %d\n", cfg.ProbeBurst)
	fmt.Fprintf(&b, "probe_window = %d\n", cfg.ProbeWindow)
	fmt.Fprintf(&b, "probe_best_k = %d\n", cfg.ProbeBestK)
	fmt.Fprintf(&b, "hysteresis_pct = %d\n", cfg.HysteresisPct)
	fmt.Fprintf(&b, "hysteresis_min = %d\n", cfg.HysteresisMin)
	fmt.Fprintf(&b, "hello_interval = %d\n", cfg.HelloInterval)
	fmt.Fprintf(&b, "dead_interval = %d\n", cfg.DeadInterval)
	fmt.Fprintf(&b, "bfd_tx_ms = %d\n", cfg.BFDTxMS)
	fmt.Fprintf(&b, "bfd_rx_ms = %d\n", cfg.BFDRxMS)
	fmt.Fprintf(&b, "bfd_mult = %d\n", cfg.BFDMult)
	return []byte(b.String())
}

// NormalizeConfig valida e normaliza todos os 18 campos via ciclo FormatINI -> ParseConfig.
func NormalizeConfig(cfg Config) Config {
	return ParseConfig("ospf.ini", FormatINI(cfg), nil)
}
