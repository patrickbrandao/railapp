package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/patrickbrandao/railapp/pkg/admin"
	"github.com/patrickbrandao/railapp/pkg/ospf"
	"github.com/patrickbrandao/railapp/pkg/servers"
)

func runCLI(cmd string, args []string, svc *admin.Service) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch cmd {
	case "overview":
		return cliOverview(ctx, args, svc)
	case "servers":
		return cliServers(ctx, args, svc)
	case "vlinks":
		return cliVLinks(ctx, args, svc)
	case "tunnels":
		return cliTunnels(ctx, args, svc)
	case "ospf":
		return cliOSPF(ctx, args, svc)
	case "topology":
		return cliTopology(ctx, args, svc)
	case "events":
		return cliEvents(args, svc)
	case "exec":
		return cliExec(ctx, args, svc)
	case "commands":
		return cliCommands(ctx, args, svc)
	case "kv":
		return cliKV(ctx, args, svc)
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func cliOverview(ctx context.Context, args []string, svc *admin.Service) error {
	fs := flag.NewFlagSet("overview", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output raw JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ov, err := svc.Overview(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(ov)
	}
	fmt.Printf("RailApp Mesh Overview (%s)\n", ov.CollectedAt)
	fmt.Printf("Local Node : %s (%s) role=%s lo4=%s lo6=%s\n",
		ov.LocalServer.SRVID, ov.LocalServer.Name, ov.LocalServer.Role, ov.LocalServer.Lo4, ov.LocalServer.Lo6)
	fmt.Printf("Workspace  : %s | keys=%d active=%d log=%d streams=%d\n",
		ov.Workspace.Workspace, ov.Workspace.Keys, ov.Workspace.KeysActive, ov.Workspace.LogCount, ov.ActiveStreams)
	fmt.Printf("Hash       : %s\n", ov.Hash.Hash)
	fmt.Printf("Summary    : servers=%d/%d online | vlinks=%d | tunnels=%d/%d active | avg_latency=%.2f ms\n\n",
		ov.ServersOnline, ov.ServersTotal, ov.VLinksTotal, ov.TunnelsActive, ov.TunnelsTotal, ov.AvgLatencyMS)
	fmt.Printf("%-5s %-16s %-9s %-6s %-16s %-7s %-6s %-6s %-24s\n",
		"SRVID", "NAME", "ROLE", "STATE", "LO4", "VLINKS", "TUNS", "LOAD", "SERVICES (kv/nd/os/frr)")
	fmt.Println(strings.Repeat("-", 104))
	for _, sv := range ov.Servers {
		st := "OFFLINE"
		if sv.Online {
			st = "ONLINE"
		}
		load := "-"
		svcs := "-/-/-/-"
		if sv.Online {
			load = fmt.Sprintf("%.2f", sv.Telemetry.Host.Load1)
			svcs = fmt.Sprintf("%s/%s/%s/%s",
				shortSvc(sv.Telemetry.Services["railapp-kvsync"]),
				shortSvc(sv.Telemetry.Services["railapp-netd"]),
				shortSvc(sv.Telemetry.Services["railapp-ospf"]),
				shortSvc(sv.Telemetry.Services["frr"]),
			)
		}
		fmt.Printf("%-5s %-16s %-9s %-6s %-16s %-7d %-6d %-6s %-24s\n",
			sv.Server.SRVID, sv.Server.Name, sv.Server.Role, st, sv.Server.Lo4,
			sv.VLinksCount, sv.TunnelsCount, load, svcs)
	}
	return nil
}

func shortSvc(s string) string {
	switch s {
	case "active":
		return "up"
	case "inactive":
		return "dn"
	case "failed":
		return "err"
	default:
		return "?"
	}
}

func cliServers(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("servers list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "Output raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		list, err := svc.ListServers(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(list)
		}
		fmt.Printf("%-5s %-16s %-9s %-6s %-7s %-16s %-24s %-8s\n",
			"SRVID", "NAME", "ROLE", "CFG", "ONLINE", "LO4", "HOSTNAME", "OVERLOAD")
		fmt.Println(strings.Repeat("-", 98))
		for _, sv := range list {
			fmt.Printf("%-5s %-16s %-9s %-6s %-7t %-16s %-24s %-8t\n",
				sv.Server.SRVID, sv.Server.Name, sv.Server.Role, sv.Server.Status, sv.Online,
				sv.Server.Lo4, sv.Server.Hostname, sv.OSPFConfig.Overload)
		}
		return nil

	case "set":
		if len(args) < 2 {
			return fmt.Errorf("usage: railapp-admin servers set <srvid> [--status ...] [--role ...] [--name ...] [--address ...] [--description ...] [--asn N]")
		}
		srvid := args[1]
		fs := flag.NewFlagSet("servers set", flag.ContinueOnError)
		status := fs.String("status", "", "on|off")
		role := fs.String("role", "", "core|edge|satellite")
		name := fs.String("name", "", "slug name")
		hostname := fs.String("hostname", "", "FQDN")
		address := fs.String("address", "", "CSV of endpoints")
		desc := fs.String("description", "\x00", "Description")
		asn := fs.Int("asn", -1, "BGP ASN (0 to disable)")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		list, err := svc.ListServers(ctx)
		if err != nil {
			return err
		}
		var patch servers.Server
		found := false
		for _, sv := range list {
			if sv.Server.SRVID == srvid {
				patch = sv.Server
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("server %s not found", srvid)
		}
		if *status != "" {
			patch.Status = *status
		}
		if *role != "" {
			patch.Role = *role
		}
		if *name != "" {
			patch.Name = *name
		}
		if *hostname != "" {
			patch.Hostname = *hostname
		}
		if *address != "" {
			patch.Address = *address
		}
		if *desc != "\x00" {
			patch.Description = *desc
		}
		if *asn >= 0 {
			patch.ASN = uint32(*asn)
		}
		updated, ver, err := svc.UpdateServer(ctx, srvid, patch)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"version": ver, "server": updated})

	default:
		return fmt.Errorf("unknown servers subcommand %q (expected list|set)", args[0])
	}
}

func cliVLinks(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("vlinks list", flag.ContinueOnError)
		srvid := fs.String("srvid", "", "Filter by server srvid")
		asJSON := fs.Bool("json", false, "Output raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		items, err := svc.ListVLinks(ctx, *srvid)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(items)
		}
		fmt.Printf("%-5s %-14s %-14s %-10s %-6s %-10s %-24s %-18s\n",
			"SRVID", "SERVER", "NAME", "TYPE", "STATUS", "IFACE", "ENDPOINT", "LOCAL")
		fmt.Println(strings.Repeat("-", 108))
		for _, it := range items {
			fmt.Printf("%-5s %-14s %-14s %-10s %-6s %-10s %-24s %-18s\n",
				it.SRVID, it.ServerName, it.VLink.Name, it.VLink.Type, it.VLink.Status,
				it.VLink.Interface, it.VLink.Endpoint, it.VLink.Local)
		}
		return nil

	case "delete":
		if len(args) < 3 {
			return fmt.Errorf("usage: railapp-admin vlinks delete <srvid> <name>")
		}
		ver, err := svc.DeleteVLink(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Printf("deleted vlinks/%s/%s (version=%s)\n", args[1], args[2], ver)
		return nil

	default:
		return fmt.Errorf("unknown vlinks subcommand %q (expected list|delete)", args[0])
	}
}

func cliTunnels(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("tunnels list", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "Output raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		items, err := svc.ListTunnels(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(items)
		}
		fmt.Printf("%-15s %-11s %-6s %-18s %-6s %-8s %-8s %-8s\n",
			"TUNNEL", "TYPE", "STATUS", "ENDPOINTS", "MTU", "COST_AB", "COST_BA", "RTT_MS")
		fmt.Println(strings.Repeat("-", 88))
		for _, tv := range items {
			eps := fmt.Sprintf("%s(%s)<->%s(%s)", tv.Tunnel.ASRVID, tv.AName, tv.Tunnel.BSRVID, tv.BName)
			if len(eps) > 18 {
				eps = fmt.Sprintf("%s<->%s", tv.Tunnel.ASRVID, tv.Tunnel.BSRVID)
			}
			fmt.Printf("%-15s %-11s %-6s %-18s %-6d %-8d %-8d %-8.2f\n",
				tv.Tunnel.Name, tv.Tunnel.Type, tv.Tunnel.Status, eps, tv.Tunnel.MTU,
				tv.CostAB, tv.CostBA, tv.RTTMinMS)
		}
		return nil

	case "set":
		if len(args) < 2 {
			return fmt.Errorf("usage: railapp-admin tunnels set <name> [--status on|off] [--ospfv2 true|false] [--ospfv3 true|false] [--bgp true|false] [--mtu N]")
		}
		name := args[1]
		fs := flag.NewFlagSet("tunnels set", flag.ContinueOnError)
		status := fs.String("status", "", "on|off")
		ospfv2 := fs.String("ospfv2", "", "true|false")
		ospfv3 := fs.String("ospfv3", "", "true|false")
		bgp := fs.String("bgp", "", "true|false")
		mtu := fs.Int("mtu", 0, "MTU")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		patch := map[string]any{}
		if *status != "" {
			patch["status"] = *status
		}
		if *ospfv2 != "" {
			patch["ospfv2"] = *ospfv2 == "true" || *ospfv2 == "1"
		}
		if *ospfv3 != "" {
			patch["ospfv3"] = *ospfv3 == "true" || *ospfv3 == "1"
		}
		if *bgp != "" {
			patch["bgp"] = *bgp == "true" || *bgp == "1"
		}
		if *mtu > 0 {
			patch["mtu"] = float64(*mtu)
		}
		saved, ver, err := svc.UpdateTunnel(ctx, name, patch)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{"version": ver, "tunnel": saved})

	case "delete":
		if len(args) < 2 {
			return fmt.Errorf("usage: railapp-admin tunnels delete <name>")
		}
		ver, err := svc.DeleteTunnel(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("deleted tunnels/%s (version=%s)\n", args[1], ver)
		return nil

	case "plan":
		fs := flag.NewFlagSet("tunnels plan", flag.ContinueOnError)
		apply := fs.Bool("apply", false, "Apply planned tunnels to kvsync")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		raw, err := svc.PlanMesh(ctx, *apply)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil

	default:
		return fmt.Errorf("unknown tunnels subcommand %q (expected list|set|delete|plan)", args[0])
	}
}

func cliOSPF(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) < 2 || args[0] != "set" {
		return fmt.Errorf("usage: railapp-admin ospf set <srvid> [--overload true|false] [--bfd true|false] [--ospfv2 true|false] [--ospfv3 true|false] [--mss-clamp true|false]")
	}
	srvid := args[1]
	fs := flag.NewFlagSet("ospf set", flag.ContinueOnError)
	overload := fs.String("overload", "", "true|false")
	bfd := fs.String("bfd", "", "true|false")
	ospfv2 := fs.String("ospfv2", "", "true|false")
	ospfv3 := fs.String("ospfv3", "", "true|false")
	mssClamp := fs.String("mss-clamp", "", "true|false")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}

	cfg := ospf.DefaultConfig()
	if list, err := svc.ListServers(ctx); err == nil {
		for _, sv := range list {
			if sv.Server.SRVID == srvid {
				cfg = sv.OSPFConfig
				break
			}
		}
	}
	if *overload != "" {
		cfg.Overload = *overload == "true" || *overload == "1"
	}
	if *bfd != "" {
		cfg.BFD = *bfd == "true" || *bfd == "1"
	}
	if *ospfv2 != "" {
		cfg.OSPFv2 = *ospfv2 == "true" || *ospfv2 == "1"
	}
	if *ospfv3 != "" {
		cfg.OSPFv3 = *ospfv3 == "true" || *ospfv3 == "1"
	}
	if *mssClamp != "" {
		cfg.MSSClamp = *mssClamp == "true" || *mssClamp == "1"
	}

	saved, ver, err := svc.PutOSPFConfig(ctx, srvid, cfg)
	if err != nil {
		return err
	}
	return printJSON(map[string]any{"version": ver, "ospf_config": saved})
}

func cliTopology(ctx context.Context, args []string, svc *admin.Service) error {
	fs := flag.NewFlagSet("topology", flag.ContinueOnError)
	from := fs.String("from", "", "Origin server srvid (defaults to local node)")
	matrix := fs.Bool("matrix", false, "Display full all-pairs cost matrix")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	snap, err := svc.Topology(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(snap)
	}

	fmt.Printf("OSPF Topology (source=%s, nodes=%d, directed_edges=%d, collected=%s)\n\n",
		snap.Source, len(snap.Nodes), len(snap.Edges), snap.CollectedAt)

	if *matrix {
		fmt.Printf("%-8s", "FROM\\TO")
		for _, n := range snap.Nodes {
			fmt.Printf(" %-8s", n.SRVID)
		}
		fmt.Println()
		fmt.Println(strings.Repeat("-", 8+9*len(snap.Nodes)))
		for _, src := range snap.Nodes {
			fmt.Printf("%-8s", src.SRVID)
			for _, dst := range snap.Nodes {
				sp := snap.Matrix[src.SRVID][dst.SRVID]
				if src.SRVID == dst.SRVID {
					fmt.Printf(" %-8s", "0")
				} else if !sp.Reachable {
					fmt.Printf(" %-8s", "∞")
				} else {
					fmt.Printf(" %-8d", sp.TotalCost)
				}
			}
			fmt.Println()
		}
		return nil
	}

	origin := *from
	if origin == "" {
		origin = snap.LocalSRVID
	}
	if origin == "" && len(snap.Nodes) > 0 {
		origin = snap.Nodes[0].SRVID
	}
	row, ok := snap.Matrix[origin]
	if !ok {
		return fmt.Errorf("origin server %q not found in topology", origin)
	}

	fmt.Printf("Shortest OSPF Paths from %s:\n", origin)
	fmt.Printf("%-6s %-16s %-10s %-10s %-6s %-26s %s\n",
		"TO", "NAME", "COST", "EST_MS", "HOPS", "PATH", "TUNNELS")
	fmt.Println(strings.Repeat("-", 102))
	var dstIDs []string
	for id := range row {
		dstIDs = append(dstIDs, id)
	}
	sort.Strings(dstIDs)
	for _, id := range dstIDs {
		sp := row[id]
		if !sp.Reachable {
			fmt.Printf("%-6s %-16s %-10s %-10s %-6s %-26s %s\n", id, sp.ToName, "UNREACH", "-", "-", "-", "-")
			continue
		}
		fmt.Printf("%-6s %-16s %-10d %-10.2f %-6d %-26s %s\n",
			id, sp.ToName, sp.TotalCost, sp.EstLatencyMS, sp.HopCount,
			strings.Join(sp.Hops, " -> "), strings.Join(sp.Tunnels, ", "))
	}
	return nil
}

func cliEvents(args []string, svc *admin.Service) error {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	key := fs.String("key", "", "Filter exact key")
	prefix := fs.String("prefix", "", "Filter key prefix")
	last := fs.String("last", "", "Relative window (e.g. 1h, 24h, 7d)")
	limit := fs.Int("limit", 50, "Maximum historical events")
	follow := fs.Bool("follow", false, "Stream live kvsync events continuously")
	asJSON := fs.Bool("json", false, "Output JSON lines")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	events, err := svc.ListEvents(ctx, admin.EventQuery{
		Key:    *key,
		Prefix: *prefix,
		Last:   *last,
		Limit:  *limit,
		Desc:   true,
	})
	if err != nil {
		return err
	}
	// Exibe em ordem cronológica crescente
	for i := len(events) - 1; i >= 0; i-- {
		printEventLine(events[i], *asJSON)
	}

	if !*follow {
		return nil
	}

	go svc.RunEventStream(ctx)
	ch, unsub := svc.Subscribe()
	defer unsub()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if *key != "" && ev.Key != *key {
				continue
			}
			if *prefix != "" && !strings.HasPrefix(ev.Key, *prefix) {
				continue
			}
			printEventLine(ev, *asJSON)
		}
	}
}

func printEventLine(ev admin.EventRecord, asJSON bool) {
	if asJSON {
		b, _ := json.Marshal(ev)
		fmt.Println(string(b))
		return
	}
	st := "PUT"
	if ev.Status == 0 {
		st = "DEL"
	}
	fmt.Printf("%s  %-3s  %-22s  %-28s  step=%d  ver=%s\n",
		ev.Timestamp, st, ev.Type, ev.Key, ev.Step, ev.Version)
}

func cliExec(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: railapp-admin exec <srvid|all> <action> [k=v ...] [--wait 8s] [--json]")
	}
	target := args[0]
	action := args[1]
	params := map[string]string{}
	waitDur := 8 * time.Second
	asJSON := false

	for i := 2; i < len(args); i++ {
		a := args[i]
		if a == "--json" {
			asJSON = true
			continue
		}
		if a == "--wait" && i+1 < len(args) {
			if d, err := time.ParseDuration(args[i+1]); err == nil {
				waitDur = d
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "--wait=") {
			if d, err := time.ParseDuration(strings.TrimPrefix(a, "--wait=")); err == nil {
				waitDur = d
			}
			continue
		}
		if k, v, ok := strings.Cut(a, "="); ok {
			params[k] = v
		}
	}

	records, err := svc.ExecCommand(ctx, target, action, params, "railapp-admin-cli", waitDur)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(records)
	}
	for _, r := range records {
		if r.Pending || r.Result == nil {
			fmt.Printf("[%s] action=%s id=%s status=PENDING\n", r.Command.TargetSRVID, r.Command.Action, r.Command.ID)
		} else if r.Result.OK {
			fmt.Printf("[%s] action=%s id=%s status=OK (%dms): %s\n",
				r.Command.TargetSRVID, r.Command.Action, r.Command.ID, r.Result.DurationMS, r.Result.Output)
		} else {
			fmt.Printf("[%s] action=%s id=%s status=ERROR (%dms): %s\n",
				r.Command.TargetSRVID, r.Command.Action, r.Command.ID, r.Result.DurationMS, r.Result.Error)
		}
	}
	return nil
}

func cliCommands(ctx context.Context, args []string, svc *admin.Service) error {
	fs := flag.NewFlagSet("commands", flag.ContinueOnError)
	limit := fs.Int("limit", 30, "Max commands")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	items, err := svc.ListCommands(ctx, *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(items)
	}
	fmt.Printf("%-20s %-6s %-16s %-8s %s\n", "REQUESTED_AT", "TARGET", "ACTION", "STATUS", "OUTPUT/ERROR")
	fmt.Println(strings.Repeat("-", 96))
	for _, r := range items {
		st := "PENDING"
		msg := ""
		if r.Result != nil {
			if r.Result.OK {
				st = "OK"
				msg = r.Result.Output
			} else {
				st = "ERROR"
				msg = r.Result.Error
			}
		}
		fmt.Printf("%-20s %-6s %-16s %-8s %s\n", r.Command.RequestedAt, r.Command.TargetSRVID, r.Command.Action, st, msg)
	}
	return nil
}

func cliKV(ctx context.Context, args []string, svc *admin.Service) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: railapp-admin kv <keys|get|delete> ...")
	}
	switch args[0] {
	case "keys":
		fs := flag.NewFlagSet("kv keys", flag.ContinueOnError)
		prefix := fs.String("prefix", "", "Key prefix")
		deleted := fs.Bool("deleted", false, "Include deleted keys")
		asJSON := fs.Bool("json", false, "Output raw JSON")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		items, err := svc.ListKeys(ctx, *prefix, *deleted)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(items)
		}
		for _, it := range items {
			fmt.Printf("%-36s  st=%d  %s\n", it.Version, it.Status, it.Key)
		}
		return nil

	case "get":
		if len(args) < 2 {
			return fmt.Errorf("usage: railapp-admin kv get <key>")
		}
		env, ok, err := svc.GetKey(ctx, args[1], true)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("key %q not found", args[1])
		}
		return printJSON(env)

	case "delete":
		if len(args) < 2 {
			return fmt.Errorf("usage: railapp-admin kv delete <key>")
		}
		ver, err := svc.DeleteKey(ctx, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("deleted %s (version=%s)\n", args[1], ver)
		return nil

	default:
		return fmt.Errorf("unknown kv subcommand %q", args[0])
	}
}
