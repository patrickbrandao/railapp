package ospf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ini"
)

const (
	DefaultStatePath      = "/run/railapp/ospf-state.json"
	DefaultFRRConfPath    = "/etc/frr/frr.conf"
	DefaultFRRDaemonsPath = "/etc/frr/daemons"
	DefaultFRRBackupPath  = "/etc/frr/frr.conf.pre-railapp.bak"
	DefaultDaemonsBakPath = "/etc/frr/daemons.pre-railapp.bak"
	DefaultSysctlConfPath = "/etc/sysctl.d/90-railapp-ospf.conf"
	FRRReloadScriptPath   = "/usr/lib/frr/frr-reload.py"
)

var (
	allowBlockOverlayV4 = netip.MustParsePrefix("169.254.0.0/16")
	allowBlockPrivateV4 = netip.MustParsePrefix("10.128.0.0/9")
	allowBlockOverlayV6 = netip.MustParsePrefix("fd00:169:254::/48")
)

// CachedDNSResolver mantém cache local de resoluções DNS de server.address com TTL de 5 minutos,
// preservando os últimos IPs conhecidos mesmo se o DNS falhar temporariamente.
type CachedDNSResolver struct {
	mu    sync.Mutex
	cache map[string]dnsCacheEntry
}

type dnsCacheEntry struct {
	addrs     []netip.Addr
	expiresAt time.Time
}

func NewCachedDNSResolver() *CachedDNSResolver {
	return &CachedDNSResolver{cache: make(map[string]dnsCacheEntry)}
}

func (r *CachedDNSResolver) Resolve(host string) []netip.Addr {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return nil
	}
	now := time.Now()
	r.mu.Lock()
	ent, hasCached := r.cache[host]
	r.mu.Unlock()
	if hasCached && now.Before(ent.expiresAt) {
		return ent.addrs
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		if hasCached {
			return ent.addrs
		}
		return nil
	}
	var norm []netip.Addr
	seen := make(map[netip.Addr]bool, len(ips))
	for _, a := range ips {
		if a.Is4In6() {
			a = netip.AddrFrom4(a.As4())
		}
		a = a.WithZone("")
		if a.IsValid() && !seen[a] {
			seen[a] = true
			norm = append(norm, a)
		}
	}
	sort.Slice(norm, func(i, j int) bool { return norm[i].Compare(norm[j]) < 0 })

	r.mu.Lock()
	r.cache[host] = dnsCacheEntry{addrs: norm, expiresAt: now.Add(5 * time.Minute)}
	r.mu.Unlock()
	return norm
}

// RenderSysctlConf gera o arquivo persistente /etc/sysctl.d/90-railapp-ospf.conf (§8.1).
func RenderSysctlConf(tunnelIfaces []string) string {
	sorted := append([]string(nil), tunnelIfaces...)
	sort.Strings(sorted)

	var b strings.Builder
	b.WriteString(ManagedHeader + "\n")
	b.WriteString("net.ipv4.ip_forward = 1\n")
	b.WriteString("net.ipv6.conf.all.forwarding = 1\n")
	b.WriteString("net.ipv4.conf.all.rp_filter = 0\n")
	b.WriteString("net.ipv4.fib_multipath_hash_policy = 1\n")
	b.WriteString("net.ipv6.fib_multipath_hash_policy = 1\n")
	b.WriteString("net.ipv4.icmp_errors_use_inbound_ifaddr = 1\n")
	seen := make(map[string]bool, len(sorted))
	for _, ifn := range sorted {
		if ifn == "" || ifn == "lo" || seen[ifn] {
			continue
		}
		seen[ifn] = true
		// Prefixo '-' evita falha no boot caso a interface dinâmica ainda não tenha sido criada pelo netd.
		fmt.Fprintf(&b, "-net.ipv4.conf.%s.rp_filter = 0\n", ifn)
	}
	return b.String()
}

// ReconcileSysctls aplica idempotentemente os sysctls obrigatórios em /proc/sys e persiste /etc/sysctl.d/90-railapp-ospf.conf.
func ReconcileSysctls(sysctlConfPath string, tunnelIfaces []string, logf func(string, ...any)) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if sysctlConfPath == "" {
		sysctlConfPath = DefaultSysctlConfPath
	}

	kv := [][2]string{
		{"/proc/sys/net/ipv4/ip_forward", "1"},
		{"/proc/sys/net/ipv6/conf/all/forwarding", "1"},
		{"/proc/sys/net/ipv4/conf/all/rp_filter", "0"},
		{"/proc/sys/net/ipv4/fib_multipath_hash_policy", "1"},
		{"/proc/sys/net/ipv6/fib_multipath_hash_policy", "1"},
		{"/proc/sys/net/ipv4/icmp_errors_use_inbound_ifaddr", "1"},
	}
	for _, ifn := range tunnelIfaces {
		if ifn == "" || ifn == "lo" {
			continue
		}
		kv = append(kv, [2]string{filepath.Join("/proc/sys/net/ipv4/conf", ifn, "rp_filter"), "0"})
	}

	for _, item := range kv {
		cur, err := os.ReadFile(item[0])
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(cur)) == item[1] {
			continue
		}
		if wErr := os.WriteFile(item[0], []byte(item[1]+"\n"), 0o644); wErr != nil && logf != nil {
			logf("sysctl write %s=%s warning: %v", item[0], item[1], wErr)
		}
	}

	rendered := []byte(RenderSysctlConf(tunnelIfaces))
	if existing, err := os.ReadFile(sysctlConfPath); err != nil || !bytes.Equal(existing, rendered) {
		if err := ini.WriteFileAtomic(sysctlConfPath, 0o755, 0o644, rendered); err != nil {
			return err
		}
	}
	return nil
}

// RenderNFTRuleset gera o script atômico para atualizar exclusivamente `table inet railapp_ospf` (§8.2)
// sem jamais tocar nas tabelas do Docker ou do iptables-nft do host.
func RenderNFTRuleset() string {
	const ifaceWildcards = `"wge-*", "wgx-*", "gre-*", "grx-*", "gee-*", "gex-*", "ipi-*", "ipx-*", "sit-*", "vxl-*", "vxx-*", "gnv-*", "gnx-*", "fou-*", "fox-*", "gue-*", "gux-*", "bud-*", "bux-*", "eoi-*", "eox-*", "ers-*", "erx-*", "esp-*", "esx-*", "isn-*", "isx-*", "ovu-*", "ovx-*", "ovt-*", "otx-*", "l2t-*", "l2x-*", "mcs-*"`
	return fmt.Sprintf(`table inet railapp_ospf
flush table inet railapp_ospf
table inet railapp_ospf {
	chain forward {
		type filter hook forward priority mangle; policy accept;
		iifname { %s } tcp flags syn / syn,rst tcp option maxseg size set rt mtu
		oifname { %s } tcp flags syn / syn,rst tcp option maxseg size set rt mtu
	}
}
`, ifaceWildcards, ifaceWildcards)
}

// NFTManager aplica de forma idempotente o MSS clamping em `table inet railapp_ospf`.
type NFTManager struct {
	mu      sync.Mutex
	applied bool
}

func (m *NFTManager) Reconcile(enabled bool, logf func(string, ...any)) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if !enabled {
		if runCmdTimeout(5*time.Second, "nft", "list", "table", "inet", "railapp_ospf") == nil {
			_ = runCmdTimeout(5*time.Second, "nft", "delete", "table", "inet", "railapp_ospf")
			if logf != nil {
				logf("removed nftables table inet railapp_ospf (mss_clamp disabled)")
			}
		}
		m.applied = false
		return nil
	}

	if m.applied && runCmdTimeout(5*time.Second, "nft", "list", "table", "inet", "railapp_ospf") == nil {
		return nil
	}

	script := RenderNFTRuleset()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft apply table inet railapp_ospf failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	m.applied = true
	if logf != nil {
		logf("reconciled nftables MSS clamping in table inet railapp_ospf")
	}
	return nil
}

// WriteRuntimeState grava atomicamente /run/railapp/ospf-state.json (0644, sem null — §11.2).
func WriteRuntimeState(path string, st RuntimeState) error {
	if path == "" {
		path = DefaultStatePath
	}
	if st.Tunnels == nil {
		st.Tunnels = make(map[string]TunnelRuntimeState)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return ini.WriteFileAtomic(path, 0o755, 0o644, raw)
}

// ReadRuntimeState carrega /run/railapp/ospf-state.json.
func ReadRuntimeState(path string) (RuntimeState, error) {
	if path == "" {
		path = DefaultStatePath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return RuntimeState{}, err
	}
	var st RuntimeState
	if err := json.Unmarshal(data, &st); err != nil {
		return RuntimeState{}, err
	}
	if st.Tunnels == nil {
		st.Tunnels = make(map[string]TunnelRuntimeState)
	}
	return st, nil
}

// RouteLeakViolation descreve uma rota OSPF que violou a Underlay Blocklist ou escapou da Allowlist (§7).
type RouteLeakViolation struct {
	Family string `json:"family"`
	Prefix string `json:"prefix"`
	Reason string `json:"reason"`
}

// AuditOSPFRoutePrefix verifica se um prefixo instalado via OSPF viola FORBIDDEN_V4/V6 ou foge da Allowlist (§7.1 e §7.2).
func AuditOSPFRoutePrefix(pfxStr string, ps PolicySet) (ok bool, reason string) {
	s := strings.TrimSpace(pfxStr)
	if s == "default" {
		return false, "default route (0.0.0.0/0 or ::/0) is strictly forbidden in OSPF"
	}
	var pfx netip.Prefix
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.IsValid() {
			return false, fmt.Sprintf("unparseable route prefix %q", s)
		}
		pfx = p.Masked()
	} else {
		addr, err := netip.ParseAddr(s)
		if err != nil || !addr.IsValid() {
			return false, fmt.Sprintf("unparseable route address %q", s)
		}
		if addr.Is4() {
			pfx = netip.PrefixFrom(addr, 32)
		} else {
			pfx = netip.PrefixFrom(addr, 128)
		}
	}

	// Barreira 1: Underlay Blocklist (DENY FIRST)
	if ps.IsForbiddenPrefix(pfx) {
		return false, "UNDERLAY LEAK: route matches FORBIDDEN underlay blocklist"
	}

	// Barreira 2: Allowlist estrita
	if pfx.Addr().Is4() {
		if pfx.Bits() >= 16 && allowBlockOverlayV4.Contains(pfx.Addr()) {
			return true, ""
		}
		if pfx.Bits() >= 9 && allowBlockPrivateV4.Contains(pfx.Addr()) {
			return true, ""
		}
		for _, auth := range ps.AuthorizedDirectV4 {
			if auth.Matches(pfx) {
				return true, ""
			}
		}
		return false, "IPv4 route outside allowlist (169.254.0.0/16, 10.128.0.0/9, or authorized direct4)"
	}

	if pfx.Bits() >= 48 && allowBlockOverlayV6.Contains(pfx.Addr()) {
		return true, ""
	}
	for _, auth := range ps.AuthorizedDirectV6 {
		if auth.Matches(pfx) {
			return true, ""
		}
	}
	return false, "IPv6 route outside allowlist (fd00:169:254::/48 or authorized direct6)"
}

// FRRController gerencia /etc/frr/daemons e /etc/frr/frr.conf com backup único, escrita atômica 0640 frr:frr,
// validação prévia vtysh -C, reload sem disrupção via frr-reload.py e updates cirúrgicos de custo via vtysh.
type FRRController struct {
	mu                sync.Mutex
	ConfPath          string
	DaemonsPath       string
	ConfBackupPath    string
	DaemonsBackupPath string
	lastStructuralKey string // frr.conf normalizado com custo neutro para detectar mudanças estruturais vs custo-only
}

func NewFRRController() *FRRController {
	return &FRRController{
		ConfPath:          DefaultFRRConfPath,
		DaemonsPath:       DefaultFRRDaemonsPath,
		ConfBackupPath:    DefaultFRRBackupPath,
		DaemonsBackupPath: DefaultDaemonsBakPath,
	}
}

func lookupFRROwner() (uid, gid int, ok bool) {
	u, err := user.Lookup("frr")
	if err != nil {
		return 0, 0, false
	}
	uid, uErr := strconv.Atoi(u.Uid)
	gid, gErr := strconv.Atoi(u.Gid)
	if grp, grpErr := user.LookupGroup("frr"); grpErr == nil {
		if g, convErr := strconv.Atoi(grp.Gid); convErr == nil {
			gid = g
			gErr = nil
		}
	}
	if uErr != nil || gErr != nil {
		return 0, 0, false
	}
	return uid, gid, true
}

func writeFRRFileAtomic(path string, content []byte) error {
	if err := ini.WriteFileAtomic(path, 0o755, 0o640, content); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o640)
	if uid, gid, ok := lookupFRROwner(); ok {
		_ = os.Chown(path, uid, gid)
	}
	return nil
}

func ensureOneTimeBackup(srcPath, bakPath string, logf func(string, ...any)) error {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if strings.HasPrefix(strings.TrimSpace(string(data)), ManagedHeader) {
		return nil
	}
	if _, err := os.Stat(bakPath); err == nil {
		return nil
	}
	if err := writeFRRFileAtomic(bakPath, data); err != nil {
		return fmt.Errorf("backup %s -> %s: %w", srcPath, bakPath, err)
	}
	if logf != nil {
		logf("created one-time legacy FRR backup %s", bakPath)
	}
	return nil
}

func validateFRRConfSyntax(confContent []byte) error {
	tmpCheck := "/run/railapp/.frr-syntax-check.conf"
	if err := writeFRRFileAtomic(tmpCheck, confContent); err != nil {
		// Fallback em /tmp se /run/railapp não existir
		tmpCheck = filepath.Join(os.TempDir(), fmt.Sprintf(".railapp-frr-check-%d.conf", os.Getpid()))
		if err2 := writeFRRFileAtomic(tmpCheck, confContent); err2 != nil {
			return err2
		}
	}
	defer os.Remove(tmpCheck)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vtysh", "-C", "-f", tmpCheck).CombinedOutput()
	if err != nil {
		return fmt.Errorf("vtysh -C dry-run rejected generated config: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ReconcileStructural reconcilia /etc/frr/daemons e mudanças estruturais de /etc/frr/frr.conf.
// Retorna applied=true caso tenha recarregado/reiniciado o FRR.
func (fc *FRRController) ReconcileStructural(
	structuralKey string,
	fullConf string,
	logf func(string, ...any),
) (bool, error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()

	if err := ensureOneTimeBackup(fc.ConfPath, fc.ConfBackupPath, logf); err != nil {
		return false, err
	}
	if err := ensureOneTimeBackup(fc.DaemonsPath, fc.DaemonsBackupPath, logf); err != nil {
		return false, err
	}

	wantDaemons := []byte(RenderFRRDaemons())
	curDaemons, dReadErr := os.ReadFile(fc.DaemonsPath)
	daemonsChanged := dReadErr != nil || !bytes.Equal(curDaemons, wantDaemons)

	curConf, cReadErr := os.ReadFile(fc.ConfPath)
	confUnmanaged := cReadErr != nil || !strings.HasPrefix(strings.TrimSpace(string(curConf)), ManagedHeader)
	frrInactive := runCmdTimeout(5*time.Second, "systemctl", "is-active", "--quiet", "frr") != nil

	if !daemonsChanged && !confUnmanaged && !frrInactive && fc.lastStructuralKey == structuralKey {
		return false, nil
	}

	confBytes := []byte(fullConf)
	if err := validateFRRConfSyntax(confBytes); err != nil {
		return false, err
	}

	if daemonsChanged {
		if err := writeFRRFileAtomic(fc.DaemonsPath, wantDaemons); err != nil {
			return false, err
		}
	}
	if err := writeFRRFileAtomic(fc.ConfPath, confBytes); err != nil {
		return false, err
	}

	if daemonsChanged || frrInactive || confUnmanaged {
		// Primeira posse gerenciada ou mudança nos daemons habilitados (ex.: desligando babeld/bgpd legados)
		_ = runCmdTimeout(10*time.Second, "systemctl", "enable", "frr")
		if err := runCmdTimeout(25*time.Second, "systemctl", "restart", "frr"); err != nil {
			return false, fmt.Errorf("systemctl restart frr failed: %w", err)
		}
		fc.lastStructuralKey = structuralKey
		if logf != nil {
			logf("applied managed FRR daemons + frr.conf via systemctl restart frr")
		}
		return true, nil
	}

	// Mudança apenas estrutural incremental em frr.conf já gerenciado: usa frr-reload.py sem reiniciar ospfd/ospf6d!
	if _, statErr := os.Stat(FRRReloadScriptPath); statErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, FRRReloadScriptPath, "--reload", fc.ConfPath).CombinedOutput()
		if err == nil {
			fc.lastStructuralKey = structuralKey
			if logf != nil {
				logf("reloaded structural changes into FRR via frr-reload.py")
			}
			return true, nil
		}
		if logf != nil {
			logf("frr-reload.py failed (%v: %s); falling back to vtysh -f", err, strings.TrimSpace(string(out)))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vtysh", "-f", fc.ConfPath).CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("vtysh -f %s failed: %w (%s)", fc.ConfPath, err, strings.TrimSpace(string(out)))
	}
	fc.lastStructuralKey = structuralKey
	if logf != nil {
		logf("applied structural changes into FRR via vtysh -f")
	}
	return true, nil
}

// ApplySurgicalCosts atualiza apenas o custo das interfaces alteradas via vtysh sem tocar nas sessões OSPF/BFD (§8.3 item 2),
// além de sincronizar o arquivo /etc/frr/frr.conf em disco para futuros restarts.
func (fc *FRRController) ApplySurgicalCosts(
	cfg Config,
	changed []FRRInterfaceConfig,
	fullConf string,
	logf func(string, ...any),
) error {
	if runtime.GOOS != "linux" || len(changed) == 0 {
		return nil
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()

	args := []string{"-c", "configure terminal"}
	for _, ic := range changed {
		if ic.IfaceName == "" || ic.IfaceName == "lo" {
			continue
		}
		cost := ic.Cost
		if cost < MinOperationalCost {
			cost = MaxMetricCost
		}
		if cfg.Overload {
			cost = MaxMetricCost
		}
		args = append(args, "-c", "interface "+ic.IfaceName)
		if cfg.OSPFv2 && ic.OSPFv2 {
			args = append(args, "-c", fmt.Sprintf("ip ospf cost %d", cost))
		}
		if cfg.OSPFv3 && ic.OSPFv3 {
			args = append(args, "-c", fmt.Sprintf("ipv6 ospf6 cost %d", cost))
		}
		args = append(args, "-c", "exit")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "vtysh", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("surgical vtysh cost update failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	_ = writeFRRFileAtomic(fc.ConfPath, []byte(fullConf))
	if logf != nil {
		for _, ic := range changed {
			logf("updated OSPF interface %s cost=%d via vtysh", ic.IfaceName, ic.Cost)
		}
	}
	return nil
}

// GracefulDrain anuncia Max-Metric administrativo (65535) por 2s antes do encerramento em SIGTERM (§8.3 item 3).
func (fc *FRRController) GracefulDrain(cfg Config, ifaces []FRRInterfaceConfig, logf func(string, ...any)) {
	if runtime.GOOS != "linux" {
		return
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()

	args := []string{"-c", "configure terminal"}
	if cfg.OSPFv2 {
		args = append(args, "-c", "router ospf", "-c", "max-metric router-lsa administrative", "-c", "exit")
	}
	if cfg.OSPFv3 {
		for _, ic := range ifaces {
			if ic.OSPFv3 && ic.IfaceName != "" && ic.IfaceName != "lo" {
				args = append(args, "-c", "interface "+ic.IfaceName, "-c", "ipv6 ospf6 cost 65535", "-c", "exit")
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	out, err := exec.CommandContext(ctx, "vtysh", args...).CombinedOutput()
	cancel()
	if err != nil {
		if logf != nil {
			logf("graceful drain vtysh warning: %v (%s)", err, strings.TrimSpace(string(out)))
		}
		return
	}
	if logf != nil {
		logf("announced OSPF Max-Metric (65535) for graceful shutdown; draining for 2s...")
	}
	time.Sleep(2 * time.Second)
}

func runCmdTimeout(timeout time.Duration, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Run()
}
