package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	lhident "github.com/patrickbrandao/go-loghub-ident"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvmesh"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func prepareCLIDataDir() {
	if os.Getenv("WORKSPACE") == "" {
		_ = os.Setenv("WORKSPACE", "railapp")
	}
	if os.Getenv("AGENT_NAME") == "" {
		_ = os.Setenv("AGENT_NAME", "railappctl")
	}
	if os.Getenv("DATADIR") == "" {
		candidates := []string{"/var/lib/railapp/cli", filepath.Join(os.TempDir(), "railapp-cli")}
		for _, dir := range candidates {
			if err := os.MkdirAll(dir, 0o755); err == nil {
				_ = os.Setenv("DATADIR", dir)
				break
			}
		}
	}
}

func main() {
	prepareCLIDataDir()
	// 1. Inicializa a identidade LogHub uma única vez antes de qualquer goroutine (go-standard.md 3.1).
	lhident.Initialize()

	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	apiBase := os.Getenv("RAILAPP_API")
	if apiBase == "" {
		apiBase = "http://127.0.0.1:48100"
	}
	etcDir := os.Getenv("RAILAPP_ETC")
	if etcDir == "" {
		etcDir = "/etc/railapp"
	}
	machineIDFile := os.Getenv("MACHINE_ID_FILE")
	if machineIDFile == "" {
		machineIDFile = "/etc/machine-id"
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "server":
		err = runServerCmd(args, apiBase, etcDir, machineIDFile)
	case "discover-vlinks":
		err = runDiscoverVLinksCmd(args, apiBase, etcDir)
	case "mesh":
		err = runMeshCmd(args, apiBase, etcDir, machineIDFile)
	case "validate":
		err = runValidateCmd(etcDir, machineIDFile)
	case "status":
		err = runStatusCmd(apiBase, etcDir, machineIDFile)
	case "peers":
		err = runPeersCmd(apiBase)
	case "ospf":
		err = runOSPFCmd(args, etcDir, machineIDFile)
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "railappctl: unknown command %q\n\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "railappctl %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `Usage: railappctl <command> [options]

Commands:
  server init                       Initialize founder server (id=1, srvid=001, role=core)
  server join --seed <host[:port]>  Join an existing mesh via seed server
  discover-vlinks [--force]         Inspect local interfaces and generate /etc/railapp/vlinks/*.ini
  mesh plan [--apply]               Plan auto-mesh tunnels (and publish to kvsync with --apply)
  validate                          Validate /etc/machine-id, /etc/gps-location and all manifests in /etc/railapp/
  status                            Display local server, kvsync hash, manifest counts and streams
  peers                             Display kvsync peers and runtime WebSocket connection status
  ospf status [--pretty]            Display runtime OSPF state, clock sync and tunnel latency costs
  ospf neighbors [--pretty]         Query OSPFv2, OSPFv3 and BFD neighbors from FRR
  ospf routes                       List installed OSPF routes and verify zero underlay leaks
  ospf render                       Render managed /etc/frr/frr.conf to stdout (dry-run)
`)
}

func daemonReachable(apiBase string) bool {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := c.Get(apiBase + "/v1/ws")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func openOfflineOrchestrator(etcDir, machineIDFile string) (*kvmesh.Orchestrator, func(), error) {
	if _, err := ini.ReadStrictMachineID(machineIDFile); err != nil {
		return nil, nil, err
	}
	if _, err := ini.ReadStrictGPSLocation(""); err != nil {
		return nil, nil, err
	}
	dbDir := "/var/lib/railapp/kvsync"
	if custom := os.Getenv("KVSYNC_DATADIR"); custom != "" {
		dbDir = custom
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return nil, nil, err
	}
	store, err := kvsync.OpenStore(filepath.Join(dbDir, "kvsync.db"), 0)
	if err != nil {
		return nil, nil, err
	}
	_ = store.EnsureWorkspace("railapp")
	eng := kvsync.NewEngine(store, lhident.AgentUUID(), "")
	orch := kvmesh.NewOrchestrator(kvmesh.Config{
		Workspace:     "railapp",
		EtcDir:        etcDir,
		MachineIDPath: machineIDFile,
		DefaultPort:   servers.DefaultKVSyncPort,
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[kvmesh] "+format+"\n", args...)
		},
	}, eng)
	cleanup := func() {
		eng.Close()
		_ = store.Close()
	}
	return orch, cleanup, nil
}

func runServerCmd(args []string, apiBase, etcDir, machineIDFile string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing subcommand: expected 'init' or 'join'")
	}
	sub := args[0]
	switch sub {
	case "init":
		if _, err := ini.ReadStrictMachineID(machineIDFile); err != nil {
			return err
		}
		if daemonReachable(apiBase) {
			c := &http.Client{Timeout: 15 * time.Second}
			resp, err := c.Post(apiBase+"/v1/railapp/init", "application/json", nil)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("daemon returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
			fmt.Println(strings.TrimSpace(string(body)))
			return nil
		}
		orch, cleanup, err := openOfflineOrchestrator(etcDir, machineIDFile)
		if err != nil {
			return err
		}
		defer cleanup()
		srv, err := orch.BootstrapLocal(lhident.Hostname())
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(srv, "", "  ")
		fmt.Println(string(out))
		return nil

	case "join":
		fs := flag.NewFlagSet("server join", flag.ContinueOnError)
		seed := fs.String("seed", "", "Seed server host[:port]")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *seed == "" && fs.NArg() > 0 {
			*seed = fs.Arg(0)
		}
		if strings.TrimSpace(*seed) == "" {
			return fmt.Errorf("missing --seed <host[:port]>")
		}
		if _, err := ini.ReadStrictMachineID(machineIDFile); err != nil {
			return err
		}
		if daemonReachable(apiBase) {
			c := &http.Client{Timeout: 65 * time.Second}
			payload, _ := json.Marshal(map[string]string{"seed": *seed})
			resp, err := c.Post(apiBase+"/v1/railapp/join", "application/json", bytes.NewReader(payload))
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("daemon returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
			}
			fmt.Println(strings.TrimSpace(string(body)))
			return nil
		}
		orch, cleanup, err := openOfflineOrchestrator(etcDir, machineIDFile)
		if err != nil {
			return err
		}
		defer cleanup()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		srv, err := orch.JoinViaSeed(ctx, *seed, lhident.Hostname())
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(srv, "", "  ")
		fmt.Println(string(out))
		return nil

	default:
		return fmt.Errorf("unknown server subcommand %q", sub)
	}
}

func runDiscoverVLinksCmd(args []string, apiBase, etcDir string) error {
	fs := flag.NewFlagSet("discover-vlinks", flag.ContinueOnError)
	force := fs.Bool("force", false, "Overwrite existing vlink .ini files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	vls, err := kvmesh.DiscoverVLinks(filepath.Join(etcDir, "vlinks"), *force)
	if err != nil {
		return err
	}
	if daemonReachable(apiBase) {
		c := &http.Client{Timeout: 10 * time.Second}
		resp, rErr := c.Post(apiBase+"/v1/railapp/reconcile", "application/json", nil)
		if rErr == nil {
			resp.Body.Close()
		}
	}
	out, _ := json.MarshalIndent(vls, "", "  ")
	fmt.Println(string(out))
	return nil
}

func runMeshCmd(args []string, apiBase, etcDir, machineIDFile string) error {
	if len(args) == 0 || args[0] != "plan" {
		return fmt.Errorf("expected 'mesh plan [--apply]'")
	}
	fs := flag.NewFlagSet("mesh plan", flag.ContinueOnError)
	apply := fs.Bool("apply", false, "Publish planned tunnels to kvsync")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if daemonReachable(apiBase) {
		u := apiBase + "/v1/railapp/mesh-plan"
		if *apply {
			u += "?apply=1"
		}
		c := &http.Client{Timeout: 30 * time.Second}
		resp, err := c.Post(u, "application/json", nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("daemon returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var pretty bytes.Buffer
		if json.Indent(&pretty, body, "", "  ") == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Println(string(body))
		}
		return nil
	}
	orch, cleanup, err := openOfflineOrchestrator(etcDir, machineIDFile)
	if err != nil {
		return err
	}
	defer cleanup()
	planned, err := orch.PlanMesh(*apply)
	if err != nil {
		return err
	}
	out, _ := json.MarshalIndent(map[string]any{
		"applied": *apply,
		"count":   len(planned),
		"tunnels": planned,
	}, "", "  ")
	fmt.Println(string(out))
	return nil
}

func runValidateCmd(etcDir, machineIDFile string) error {
	var warnings []string
	warnFn := func(file string, line int, key string, msg string) {
		warnings = append(warnings, fmt.Sprintf("%s:%d [%s] %s", file, line, key, msg))
	}

	crid, err := ini.ReadStrictMachineID(machineIDFile)
	if err != nil {
		return err
	}
	localSrv, err := servers.LoadLocalServer(filepath.Join(etcDir, "server.ini"), machineIDFile, false, warnFn)
	if err != nil {
		return err
	}
	inv, err := servers.LoadServersDir(filepath.Join(etcDir, "servers"), warnFn)
	if err != nil {
		return err
	}
	vls, err := vlinks.LoadVLinksDir(filepath.Join(etcDir, "vlinks"), false, warnFn)
	if err != nil {
		return err
	}
	tuns, err := tunnels.LoadTunnelsDir(filepath.Join(etcDir, "tunnels"), false, warnFn)
	if err != nil {
		return err
	}

	issues := tunnels.ValidateLocalTunnels(localSrv.SRVID, tuns, vls)
	report := map[string]any{
		"valid":         len(issues) == 0,
		"machine_id":    crid,
		"gps_location":  localSrv.GPS,
		"local_server":  localSrv,
		"servers_count": len(inv),
		"vlinks_count":  len(vls),
		"tunnels_count": len(tuns),
		"warnings":      warnings,
		"tunnel_issues": issues,
	}
	out, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(out))
	if len(issues) > 0 {
		return fmt.Errorf("validation found %d tunnel issue(s)", len(issues))
	}
	return nil
}

func runStatusCmd(apiBase, etcDir, machineIDFile string) error {
	if daemonReachable(apiBase) {
		c := &http.Client{Timeout: 5 * time.Second}
		resp, err := c.Get(apiBase + "/v1/railapp/status")
		if err == nil {
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode == http.StatusOK {
				var pretty bytes.Buffer
				if json.Indent(&pretty, body, "", "  ") == nil {
					fmt.Println(pretty.String())
				} else {
					fmt.Println(string(body))
				}
				return nil
			}
		}
	}
	localSrv, _ := servers.LoadLocalServer(filepath.Join(etcDir, "server.ini"), machineIDFile, false, nil)
	inv, _ := servers.LoadServersDir(filepath.Join(etcDir, "servers"), nil)
	vls, _ := vlinks.LoadVLinksDir(filepath.Join(etcDir, "vlinks"), false, nil)
	tuns, _ := tunnels.LoadTunnelsDir(filepath.Join(etcDir, "tunnels"), false, nil)
	out, _ := json.MarshalIndent(map[string]any{
		"daemon":        "offline",
		"local_server":  localSrv,
		"servers_count": len(inv),
		"vlinks_count":  len(vls),
		"tunnels_count": len(tuns),
	}, "", "  ")
	fmt.Println(string(out))
	return nil
}

func runPeersCmd(apiBase string) error {
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(apiBase + "/v1/peers")
	if err != nil {
		return fmt.Errorf("failed to reach railapp-kvsync at %s: %w", apiBase, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil {
		fmt.Println(pretty.String())
	} else {
		fmt.Println(string(body))
	}
	return nil
}
