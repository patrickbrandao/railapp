package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ospf"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func runOSPFCmd(args []string, etcDir, machineIDFile string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing subcommand: expected 'status', 'neighbors', 'routes' or 'render'")
	}
	statePath := os.Getenv("RAILAPP_OSPF_STATE")
	if statePath == "" {
		statePath = ospf.DefaultStatePath
	}

	sub := args[0]
	switch sub {
	case "status":
		fs := flag.NewFlagSet("ospf status", flag.ContinueOnError)
		pretty := fs.Bool("pretty", false, "Format OSPF status as human-readable table")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		st, err := ospf.ReadRuntimeState(statePath)
		if err != nil {
			return fmt.Errorf("read %s: %w", statePath, err)
		}
		if *pretty {
			printPrettyOSPFStatus(st)
			return nil
		}
		out, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil

	case "neighbors":
		return runOSPFNeighborsCmd(args[1:])

	case "routes":
		return runOSPFRoutesCmd(etcDir, machineIDFile)

	case "render":
		return runOSPFRenderCmd(etcDir, machineIDFile, statePath)

	default:
		return fmt.Errorf("unknown ospf subcommand %q (expected status|neighbors|routes|render)", sub)
	}
}

func printPrettyOSPFStatus(st ospf.RuntimeState) {
	fmt.Printf("SRVID: %s | Router-ID: %s | Updated: %s\n", st.SRVID, st.RouterID, st.UpdatedAt)
	fmt.Printf("Clock Synced: %t (esterror=%d us) | OSPFv2=%t OSPFv3=%t BFD=%t Overload=%t\n",
		st.ClockSynced, st.ClockEsterrorUs, st.OSPFv2Enabled, st.OSPFv3Enabled, st.BFDEnabled, st.Overload)
	fmt.Printf("Underlay Blocklist: FORBIDDEN_V4=%d | FORBIDDEN_V6=%d | Active Tunnels=%d\n\n",
		st.ForbiddenV4Count, st.ForbiddenV6Count, len(st.Tunnels))

	fmt.Printf("%-15s %-5s %-4s %-19s %-4s %-5s %-10s %-10s %-10s %-9s %-9s\n",
		"TUNNEL", "PEER", "ROLE", "MODE", "SAMP", "FAILS", "RTT_MIN_US", "TX_AVG_US", "RX_AVG_US", "CALC_COST", "APPL_COST")
	fmt.Println(strings.Repeat("-", 108))

	var names []string
	for k := range st.Tunnels {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, n := range names {
		ts := st.Tunnels[n]
		fmt.Printf("%-15s %-5s %-4s %-19s %-4d %-5d %-10d %-10d %-10d %-9d %-9d\n",
			ts.Name, ts.PeerSRVID, ts.Role, ts.Mode, ts.SamplesCount, ts.ConsecutiveFailures,
			ts.RTTMinUs, ts.TxBestAvgUs, ts.RxBestAvgUs, ts.CalculatedCost, ts.AppliedCost)
	}
}

func execVtyshJSON(cmdStr string) json.RawMessage {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vtysh", "-c", cmdStr).Output()
	if err != nil {
		return json.RawMessage(`{}`)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	var js json.RawMessage
	if json.Unmarshal([]byte(trimmed), &js) == nil {
		return js
	}
	rawStr, _ := json.Marshal(trimmed)
	return rawStr
}

func runOSPFNeighborsCmd(args []string) error {
	fs := flag.NewFlagSet("ospf neighbors", flag.ContinueOnError)
	pretty := fs.Bool("pretty", false, "Display raw vtysh tables")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pretty {
		for _, c := range []string{"show ip ospf neighbor", "show ipv6 ospf6 neighbor", "show bfd peers brief"} {
			fmt.Printf("=== %s ===\n", c)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			out, _ := exec.CommandContext(ctx, "vtysh", "-c", c).CombinedOutput()
			cancel()
			fmt.Println(strings.TrimSpace(string(out)))
		}
		return nil
	}
	report := map[string]any{
		"ospfv2": execVtyshJSON("show ip ospf neighbor json"),
		"ospfv3": execVtyshJSON("show ipv6 ospf6 neighbor json"),
		"bfd":    execVtyshJSON("show bfd peers json"),
	}
	out, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}

type ipRouteJSONEntry struct {
	Dst      string `json:"dst"`
	Protocol string `json:"protocol"`
	Dev      string `json:"dev"`
	Gateway  string `json:"gateway"`
	Metric   int    `json:"metric"`
}

func queryKernelOSPFRoutes(ipv6 bool) ([]ipRouteJSONEntry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var args []string
	if ipv6 {
		args = []string{"-6", "-j", "route", "show", "proto", "ospf"}
	} else {
		args = []string{"-4", "-j", "route", "show", "proto", "ospf"}
	}
	out, err := exec.CommandContext(ctx, "ip", args...).Output()
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return []ipRouteJSONEntry{}, nil
	}
	var entries []ipRouteJSONEntry
	if err := json.Unmarshal([]byte(trimmed), &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []ipRouteJSONEntry{}
	}
	return entries, nil
}

func loadManifestPolicyAndConfig(etcDir, machineIDFile string) (
	ospf.Config,
	servers.Server,
	map[string]servers.Server,
	map[string]vlinks.VLink,
	map[string]tunnels.Tunnel,
	ospf.PolicySet,
	error,
) {
	cfg, err := ospf.LoadConfig(filepath.Join(etcDir, "ospf.ini"), nil)
	if err != nil {
		return ospf.Config{}, servers.Server{}, nil, nil, nil, ospf.PolicySet{}, err
	}
	localSrv, err := servers.LoadLocalServer(filepath.Join(etcDir, "server.ini"), machineIDFile, false, nil)
	if err != nil {
		return ospf.Config{}, servers.Server{}, nil, nil, nil, ospf.PolicySet{}, err
	}
	allSrvs, err := servers.LoadServersDir(filepath.Join(etcDir, "servers"), nil)
	if err != nil {
		return ospf.Config{}, servers.Server{}, nil, nil, nil, ospf.PolicySet{}, err
	}
	if localSrv.SRVID != "" {
		if _, ok := allSrvs[localSrv.SRVID]; !ok {
			allSrvs[localSrv.SRVID] = localSrv
		}
	}
	localVLs, err := vlinks.LoadVLinksDir(filepath.Join(etcDir, "vlinks"), false, nil)
	if err != nil {
		return ospf.Config{}, servers.Server{}, nil, nil, nil, ospf.PolicySet{}, err
	}
	allTuns, err := tunnels.LoadTunnelsDir(filepath.Join(etcDir, "tunnels"), false, nil)
	if err != nil {
		return ospf.Config{}, servers.Server{}, nil, nil, nil, ospf.PolicySet{}, err
	}
	dns := ospf.NewCachedDNSResolver()
	ps := ospf.BuildPolicySet(localSrv, allSrvs, localVLs, allTuns, dns.Resolve, nil)
	return cfg, localSrv, allSrvs, localVLs, allTuns, ps, nil
}

func runOSPFRoutesCmd(etcDir, machineIDFile string) error {
	_, localSrv, _, _, _, ps, err := loadManifestPolicyAndConfig(etcDir, machineIDFile)
	if err != nil {
		return err
	}

	routesV4, err4 := queryKernelOSPFRoutes(false)
	if err4 != nil {
		return fmt.Errorf("query IPv4 FIB OSPF routes: %w", err4)
	}
	routesV6, err6 := queryKernelOSPFRoutes(true)
	if err6 != nil {
		return fmt.Errorf("query IPv6 FIB OSPF routes: %w", err6)
	}

	leaks := make([]ospf.RouteLeakViolation, 0)
	for _, r := range routesV4 {
		if ok, reason := ospf.AuditOSPFRoutePrefix(r.Dst, ps); !ok {
			leaks = append(leaks, ospf.RouteLeakViolation{Family: "ipv4", Prefix: r.Dst, Reason: reason})
		}
	}
	for _, r := range routesV6 {
		if ok, reason := ospf.AuditOSPFRoutePrefix(r.Dst, ps); !ok {
			leaks = append(leaks, ospf.RouteLeakViolation{Family: "ipv6", Prefix: r.Dst, Reason: reason})
		}
	}

	report := map[string]any{
		"clean":              len(leaks) == 0,
		"srvid":              localSrv.SRVID,
		"router_id":          localSrv.Lo4,
		"forbidden_v4_count": len(ps.ForbiddenV4),
		"forbidden_v6_count": len(ps.ForbiddenV6),
		"ipv4_ospf_count":    len(routesV4),
		"ipv6_ospf_count":    len(routesV6),
		"ipv4_routes":        routesV4,
		"ipv6_routes":        routesV6,
		"leaks":              leaks,
	}
	out, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(out))

	if len(leaks) > 0 {
		return fmt.Errorf("UNDERLAY/POLICY VIOLATION: detected %d forbidden OSPF route(s) in FIB", len(leaks))
	}
	return nil
}

func runOSPFRenderCmd(etcDir, machineIDFile, statePath string) error {
	cfg, localSrv, allSrvs, localVLs, allTuns, ps, err := loadManifestPolicyAndConfig(etcDir, machineIDFile)
	if err != nil {
		return err
	}
	// No modo render (dry-run), usa interfaces UP se existirem, mas se nenhum túnel estiver UP no host de inspeção,
	// renderiza todos os túneis elegíveis do manifesto para permitir auditoria offline completa.
	upIfaces, _ := ospf.ListUpInterfaces()
	elig := ospf.SelectEligibleTunnels(cfg, localSrv, allSrvs, localVLs, allTuns, ps, upIfaces)
	if len(elig) == 0 {
		elig = ospf.SelectEligibleTunnels(cfg, localSrv, allSrvs, localVLs, allTuns, ps, nil)
	}

	costs := make(map[string]uint16)
	if st, sErr := ospf.ReadRuntimeState(statePath); sErr == nil {
		for k, ts := range st.Tunnels {
			if ts.AppliedCost >= ospf.MinOperationalCost {
				costs[k] = ts.AppliedCost
			}
		}
	}

	ifaces := ospf.BuildFRRInterfaces(cfg, elig, costs)
	fmt.Print(ospf.RenderFRRConf(cfg, localSrv, ps, ifaces))
	return nil
}
