package kvmesh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/patrickbrandao/go-loghub-uuidv7"
	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// RemoteCommand representa uma ordem operacional enviada via kvsync em commands/<srvid>/<uuid>.
type RemoteCommand struct {
	ID          string            `json:"id"`
	TargetSRVID string            `json:"target_srvid"`
	Action      string            `json:"action"` // reconcile | discover-vlinks | mesh-plan | ospf-overload | service-restart | service-reload
	Params      map[string]string `json:"params"`
	RequestedBy string            `json:"requested_by"`
	RequestedAt string            `json:"requested_at"`
}

// RemoteCommandResult representa a resposta publicada pelo nó em command_results/<srvid>/<uuid>.
type RemoteCommandResult struct {
	ID          string `json:"id"`
	TargetSRVID string `json:"target_srvid"`
	Action      string `json:"action"`
	OK          bool   `json:"ok"`
	Output      string `json:"output"`
	Error       string `json:"error"`
	ExecutedAt  string `json:"executed_at"`
	DurationMS  int64  `json:"duration_ms"`
}

// remoteOSPFConfig espelha os 18 campos de /etc/railapp/ospf.ini sem gerar ciclo de importação com pkg/ospf.
type remoteOSPFConfig struct {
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

func defaultRemoteOSPFConfig() remoteOSPFConfig {
	return remoteOSPFConfig{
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

func formatRemoteOSPFINI(cfg remoteOSPFConfig) []byte {
	if cfg.Status != "off" {
		cfg.Status = "on"
	}
	if cfg.ProbePort < 1024 || cfg.ProbePort > 65535 || cfg.ProbePort == 48100 {
		cfg.ProbePort = 48101
	}
	if cfg.ProbeInterval < 5 || cfg.ProbeInterval > 300 {
		cfg.ProbeInterval = 15
	}
	if cfg.ProbeBurst < 1 || cfg.ProbeBurst > 10 {
		cfg.ProbeBurst = 3
	}
	if cfg.ProbeWindow < 1 || cfg.ProbeWindow > 60 {
		cfg.ProbeWindow = 8
	}
	if cfg.ProbeBestK < 1 || cfg.ProbeBestK > cfg.ProbeWindow {
		cfg.ProbeBestK = min(3, cfg.ProbeWindow)
	}
	if cfg.HelloInterval < 1 || cfg.HelloInterval > 60 {
		cfg.HelloInterval = 5
	}
	if cfg.DeadInterval <= cfg.HelloInterval || cfg.DeadInterval > 240 {
		cfg.DeadInterval = 4 * cfg.HelloInterval
	}
	if cfg.BFDTxMS < 50 || cfg.BFDTxMS > 5000 {
		cfg.BFDTxMS = 300
	}
	if cfg.BFDRxMS < 50 || cfg.BFDRxMS > 5000 {
		cfg.BFDRxMS = 300
	}
	if cfg.BFDMult < 2 || cfg.BFDMult > 20 {
		cfg.BFDMult = 3
	}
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

func loadLocalRemoteOSPFConfig(path string) remoteOSPFConfig {
	cfg := defaultRemoteOSPFConfig()
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	doc := ini.Parse(path, raw, nil)
	for _, e := range doc.Entries {
		switch e.Key {
		case "status":
			if strings.ToLower(strings.TrimSpace(e.Value)) == "off" {
				cfg.Status = "off"
			} else {
				cfg.Status = "on"
			}
		case "ospfv2":
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				cfg.OSPFv2 = b
			}
		case "ospfv3":
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				cfg.OSPFv3 = b
			}
		case "bfd":
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				cfg.BFD = b
			}
		case "overload":
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				cfg.Overload = b
			}
		case "mss_clamp":
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				cfg.MSSClamp = b
			}
		}
	}
	return cfg
}

var allowedManagedServices = map[string]bool{
	"railapp-kvsync": true,
	"railapp-netd":   true,
	"railapp-ospf":   true,
	"railapp-admin":  true,
	"frr":            true,
}

// syncVLinksBidirectionalLocked reconcilia /etc/railapp/vlinks/*.ini com vlinks/<mySRVID>/* no kvsync.
// Se uma chave no kvsync tiver versão mais nova originada por outro agente (ex.: railapp-admin),
// ela é materializada no disco antes da publicação local, permitindo edição/exclusão remota de vlinks.
func (o *Orchestrator) syncVLinksBidirectionalLocked(mySRVID string) error {
	pfx := "vlinks/" + mySRVID + "/"
	existingItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          pfx,
		IncludeDeleted:  true,
		IncludeEnvelope: true,
	})
	if err != nil {
		return err
	}

	if o.appliedVLinkVer == nil {
		o.appliedVLinkVer = make(map[string]string)
	}

	for _, it := range existingItems {
		name := strings.TrimPrefix(it.Key, pfx)
		if !vlinks.ValidName(name) {
			continue
		}
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		if o.appliedVLinkVer[it.Key] == it.Version {
			continue
		}
		if env.From != "" && !strings.EqualFold(env.From, o.engine.AgentUUID()) {
			iniPath := filepath.Join(o.cfg.VLinksDir(), name+".ini")
			if it.Status == 0 {
				_ = os.Remove(iniPath)
				o.cfg.Logf("remote vlink deleted: %s (version=%s)", name, it.Version)
			} else if vl, ok := decodeVLinkFromKeyItem(it, name); ok {
				writeIfChanged(iniPath, 0o755, 0o644, vlinks.FormatINI(vl))
				o.cfg.Logf("remote vlink applied: %s (version=%s)", name, it.Version)
			}
		}
		o.appliedVLinkVer[it.Key] = it.Version
	}

	return o.publishLocalVLinksLocked(mySRVID)
}

// materializeOSPFLocked aplica ospf/<mySRVID> do kvsync em /etc/railapp/ospf.ini quando presente.
func (o *Orchestrator) materializeOSPFLocked(mySRVID string) error {
	key := "ospf/" + mySRVID
	_, rawEnv, ok, err := o.engine.Store().GetKey(o.cfg.Workspace, key, false)
	if err != nil || !ok {
		return err
	}
	var env kvsync.Envelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		return nil
	}
	cfg := defaultRemoteOSPFConfig()
	if err := json.Unmarshal(env.Payload.Value, &cfg); err != nil {
		return nil
	}
	ospfPath := filepath.Join(o.cfg.EtcDir, "ospf.ini")
	content := formatRemoteOSPFINI(cfg)
	if existing, rErr := os.ReadFile(ospfPath); rErr != nil || !bytes.Equal(existing, content) {
		writeIfChanged(ospfPath, 0o755, 0o644, content)
		o.cfg.Logf("materialized remote ospf.ini from kvsync key=%s", key)
	}
	return nil
}

// processRemoteCommandsLocked verifica e executa comandos pendentes em commands/<mySRVID>/<uuid>.
func (o *Orchestrator) processRemoteCommandsLocked(mySRVID string) error {
	reqPfx := "commands/" + mySRVID + "/"
	resPfx := "command_results/" + mySRVID + "/"

	reqItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          reqPfx,
		IncludeDeleted:  false,
		IncludeEnvelope: true,
	})
	if err != nil || len(reqItems) == 0 {
		return err
	}

	resItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          resPfx,
		IncludeDeleted:  true,
		IncludeEnvelope: false,
	})
	if err != nil {
		return err
	}
	done := make(map[string]bool, len(resItems))
	for _, r := range resItems {
		done[strings.TrimPrefix(r.Key, resPfx)] = true
	}

	now := time.Now().UTC()
	for _, it := range reqItems {
		cmdID := strings.TrimPrefix(it.Key, reqPfx)
		if cmdID == "" || done[cmdID] {
			continue
		}
		// Evita reexecutar comandos muito antigos (> 10 min) em nós que acabaram de subir
		if u, uErr := uuidv7.Parse(it.Version); uErr == nil {
			if ts, ok := u.Timestamp(); ok && now.Sub(ts) > 10*time.Minute {
				continue
			}
		}

		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		var cmd RemoteCommand
		if json.Unmarshal(env.Payload.Value, &cmd) != nil {
			continue
		}
		if cmd.ID == "" {
			cmd.ID = cmdID
		}
		if cmd.TargetSRVID == "" {
			cmd.TargetSRVID = mySRVID
		}

		start := time.Now()
		output, execErr := o.executeRemoteCommandLocked(mySRVID, cmd)
		res := RemoteCommandResult{
			ID:          cmd.ID,
			TargetSRVID: mySRVID,
			Action:      cmd.Action,
			OK:          execErr == nil,
			Output:      strings.TrimSpace(output),
			Error:       "",
			ExecutedAt:  time.Now().UTC().Format(time.RFC3339),
			DurationMS:  time.Since(start).Milliseconds(),
		}
		if execErr != nil {
			res.Error = execErr.Error()
		}
		_, _, _ = o.engine.PutLocal(o.cfg.Workspace, resPfx+cmdID, "kvsync.command_result", 1, 0, res)
		o.cfg.Logf("executed remote command id=%s action=%s ok=%t err=%q", cmdID, cmd.Action, res.OK, res.Error)
	}
	return nil
}

func (o *Orchestrator) executeRemoteCommandLocked(mySRVID string, cmd RemoteCommand) (string, error) {
	action := strings.ToLower(strings.TrimSpace(cmd.Action))
	switch action {
	case "reconcile":
		o.TriggerReconcile()
		return "reconciliation scheduled", nil

	case "discover-vlinks":
		force := cmd.Params["force"] == "true" || cmd.Params["force"] == "1"
		discovered, err := DiscoverVLinks(o.cfg.VLinksDir(), force)
		if err != nil {
			return "", err
		}
		_ = o.publishLocalVLinksLocked(mySRVID)
		return fmt.Sprintf("discovered %d vlinks", len(discovered)), nil

	case "mesh-plan":
		apply := cmd.Params["apply"] == "true" || cmd.Params["apply"] == "1"
		allSrvs, vlinksBySrv, existingTuns, err := o.collectMeshStateLocked()
		if err != nil {
			return "", err
		}
		planned, err := PlanAutoMesh(allSrvs, vlinksBySrv, existingTuns)
		if err != nil {
			return "", err
		}
		if apply {
			for _, tun := range planned {
				_, _, _ = o.engine.PutLocal(o.cfg.Workspace, "tunnels/"+tun.Name, "kvsync.tunnel", 1, 0, tun)
			}
		}
		return fmt.Sprintf("planned %d tunnels (applied=%t)", len(planned), apply), nil

	case "ospf-overload":
		val := strings.ToLower(strings.TrimSpace(cmd.Params["overload"]))
		if val == "" {
			val = strings.ToLower(strings.TrimSpace(cmd.Params["value"]))
		}
		overload := val == "on" || val == "true" || val == "1"
		ospfPath := filepath.Join(o.cfg.EtcDir, "ospf.ini")
		cfg := loadLocalRemoteOSPFConfig(ospfPath)
		cfg.Overload = overload
		writeIfChanged(ospfPath, 0o755, 0o644, formatRemoteOSPFINI(cfg))
		_, _, _ = o.engine.PutLocal(o.cfg.Workspace, "ospf/"+mySRVID, "kvsync.ospf", 1, 0, cfg)
		return fmt.Sprintf("ospf overload=%t applied", overload), nil

	case "service-restart", "service-reload":
		svc := strings.TrimSpace(cmd.Params["service"])
		if !allowedManagedServices[svc] {
			return "", fmt.Errorf("service %q is not in allowlist", svc)
		}
		if runtime.GOOS != "linux" {
			return fmt.Sprintf("simulated %s on %s (non-linux)", action, svc), nil
		}
		verb := "restart"
		if action == "service-reload" {
			verb = "reload-or-restart"
		}
		if svc == "railapp-kvsync" {
			go func() {
				time.Sleep(1500 * time.Millisecond)
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				_ = exec.CommandContext(ctx, "systemctl", verb, svc).Run()
			}()
			return fmt.Sprintf("scheduled systemctl %s %s", verb, svc), nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "systemctl", verb, svc).CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("systemctl %s %s failed: %w", verb, svc, err)
		}
		return fmt.Sprintf("systemctl %s %s: ok", verb, svc), nil

	default:
		return "", fmt.Errorf("unsupported remote command action %q", cmd.Action)
	}
}
