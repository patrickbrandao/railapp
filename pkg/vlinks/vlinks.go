package vlinks

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/patrickbrandao/railapp/pkg/ini"
)

const DefaultVLinksDir = "/etc/railapp/vlinks"

var (
	reVLinkName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	reGroup     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	reNetOrProv = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	reIface     = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,15}$`)
	reDigits    = regexp.MustCompile(`^[0-9]+$`)

	validTypes = map[string]int{
		"wan4":      4,
		"wan6":      6,
		"loopback4": 4,
		"loopback6": 6,
		"dnat4":     4,
		"dnat6":     6,
		"nat4":      4,
		"nat6":      6,
		"lan4":      4,
		"lan6":      6,
	}

	knownVLinkKeys = map[string]bool{
		"uuid":        true,
		"status":      true,
		"type":        true,
		"network":     true,
		"direction":   true,
		"trusted":     true,
		"group":       true,
		"provider":    true,
		"description": true,
		"interface":   true,
		"mtu":         true,
		"bw_up":       true,
		"bw_down":     true,
		"local":       true,
		"gateway":     true,
		"bind":        true,
		"endpoint":    true,
		"protocols":   true,
		"udp_sports":  true,
		"udp_dports":  true,
		"tcp_sports":  true,
		"tcp_dports":  true,
	}
)

// VLink representa exatamente as 23 propriedades do manifesto de link virtual (sem null).
type VLink struct {
	Name        string `json:"name"`
	UUID        string `json:"uuid"`
	Status      string `json:"status"`
	Type        string `json:"type"`
	Network     string `json:"network"`
	Direction   string `json:"direction"`
	Trusted     bool   `json:"trusted"`
	Group       string `json:"group"`
	Provider    string `json:"provider"`
	Description string `json:"description"`
	Interface   string `json:"interface"`
	MTU         int    `json:"mtu"`
	BWUp        int    `json:"bw_up"`
	BWDown      int    `json:"bw_down"`
	Local       string `json:"local"`
	Gateway     string `json:"gateway"`
	Bind        string `json:"bind"`
	Endpoint    string `json:"endpoint"`
	Protocols   string `json:"protocols"`
	UDPSPorts   string `json:"udp_sports"`
	UDPDPorts   string `json:"udp_dports"`
	TCPSPorts   string `json:"tcp_sports"`
	TCPDPorts   string `json:"tcp_dports"`
}

// ValidName informa se name obedece ^[a-z][a-z0-9-]{0,62}$.
func ValidName(name string) bool {
	return reVLinkName.MatchString(name)
}

// Family retorna 4 ou 6 conforme o sufixo de v.Type (padrão 4).
func Family(vtype string) int {
	if f, ok := validTypes[vtype]; ok {
		return f
	}
	if strings.HasSuffix(vtype, "6") {
		return 6
	}
	return 4
}

// ParseCIDR valida notação <ip>/<prefix> preservando bits de host (prefixo 1..32 em v4 ou 1..128 em v6).
func ParseCIDR(raw string, family int) (canonCIDR string, ipOnly string, ok bool) {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "/") {
		return "", "", false
	}
	p, err := netip.ParsePrefix(s)
	if err != nil || !p.IsValid() {
		return "", "", false
	}
	addr := p.Addr()
	if addr.Is4In6() {
		return "", "", false
	}
	bits := p.Bits()
	if family == 4 {
		if !addr.Is4() || bits < 1 || bits > 32 {
			return "", "", false
		}
	} else if family == 6 {
		if !addr.Is6() || bits < 1 || bits > 128 {
			return "", "", false
		}
	} else {
		return "", "", false
	}
	ipStr := addr.String()
	return fmt.Sprintf("%s/%d", ipStr, bits), ipStr, true
}

// ParsePureIP valida IP puro sem máscara da família informada (4 ou 6).
func ParsePureIP(raw string, family int) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "/") {
		return "", false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.IsValid() || addr.Is4In6() || addr.Zone() != "" {
		return "", false
	}
	if family == 4 && !addr.Is4() {
		return "", false
	}
	if family == 6 && !addr.Is6() {
		return "", false
	}
	return addr.String(), true
}

// PortRange representa um item <P> ou <inicio>-<fim> de expressão de portas.
type PortRange struct {
	Start int
	End   int
}

// ParsePortExpr valida e normaliza uma expressão de portas TCP/UDP.
func ParsePortExpr(raw string) (string, []PortRange, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil, true
	}
	items := strings.Split(s, ",")
	var norm []string
	var ranges []PortRange
	for _, it := range items {
		part := strings.TrimSpace(it)
		if part == "" {
			return "", nil, false
		}
		if strings.Contains(part, "-") {
			bounds := strings.Split(part, "-")
			if len(bounds) != 2 {
				return "", nil, false
			}
			loStr := strings.TrimSpace(bounds[0])
			hiStr := strings.TrimSpace(bounds[1])
			if !reDigits.MatchString(loStr) || !reDigits.MatchString(hiStr) {
				return "", nil, false
			}
			lo, err1 := strconv.Atoi(loStr)
			hi, err2 := strconv.Atoi(hiStr)
			if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
				return "", nil, false
			}
			norm = append(norm, fmt.Sprintf("%d-%d", lo, hi))
			ranges = append(ranges, PortRange{Start: lo, End: hi})
		} else {
			if !reDigits.MatchString(part) {
				return "", nil, false
			}
			p, err := strconv.Atoi(part)
			if err != nil || p < 1 || p > 65535 {
				return "", nil, false
			}
			norm = append(norm, strconv.Itoa(p))
			ranges = append(ranges, PortRange{Start: p, End: p})
		}
	}
	return strings.Join(norm, ","), ranges, true
}

// PortAllowed verifica se port (1..65535) é permitida por expr ("" significa sem restrição).
func PortAllowed(expr string, port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	if strings.TrimSpace(expr) == "" {
		return true
	}
	_, ranges, ok := ParsePortExpr(expr)
	if !ok {
		return false
	}
	for _, r := range ranges {
		if port >= r.Start && port <= r.End {
			return true
		}
	}
	return false
}

// viableElementary retorna os conjuntos de protocolos elementares viáveis para (vtype, gateway).
func viableElementary(vtype, gateway string) (udpSet, tcpSet, ipSet []string, hasSCTP bool) {
	f := strconv.Itoa(Family(vtype))
	isNAT := vtype == "nat4" || vtype == "nat6"
	isLAN := vtype == "lan4" || vtype == "lan6"

	// UDP roaming/session
	udpSet = []string{
		"ipsec-natt" + f,
		"l2tp" + f,
		"openvpn-udp" + f,
		"wireguard" + f,
	}
	if !isNAT {
		udpSet = append(udpSet,
			"bareudp"+f,
			"fou"+f,
			"geneve"+f,
			"gue"+f,
			"vxlan"+f,
		)
	}
	if isLAN {
		udpSet = append(udpSet, "vxlan-mcast"+f)
	}
	sort.Strings(udpSet)

	tcpSet = []string{"openvpn-tcp" + f}
	hasSCTP = true

	if !isNAT {
		if f == "4" {
			ipSet = []string{"eoip4", "erspan4", "esp4", "gre4", "gretap4", "ipip4", "sit4"}
		} else {
			ipSet = []string{"eoip6", "erspan6", "esp6", "gre6", "gretap6", "ip6tnl"}
		}
		if isLAN && gateway == "" {
			ipSet = append(ipSet, "macsec")
		}
		sort.Strings(ipSet)
	}
	return udpSet, tcpSet, ipSet, hasSCTP
}

type protoState struct {
	elem           map[string]bool
	udpGroupActive bool
	tcpGroupActive bool
	sctpActive     bool
}

// resolveProtocolToken resolve um token (sem o '-' inicial) para a lista de protocolos/flags do vlink.
func applyProtocolToken(st *protoState, token string, include bool, vtype, gateway string, file string, line int, warn ini.WarnFunc) {
	f := strconv.Itoa(Family(vtype))
	opp := "6"
	if f == "6" {
		opp = "4"
	}
	udpViable, tcpViable, ipViable, _ := viableElementary(vtype, gateway)
	udpMap := make(map[string]bool, len(udpViable))
	for _, p := range udpViable {
		udpMap[p] = true
	}
	ipMap := make(map[string]bool, len(ipViable))
	for _, p := range ipViable {
		ipMap[p] = true
	}

	t := strings.ToLower(strings.TrimSpace(token))
	if t == "" {
		return
	}

	if t == "none" {
		if include {
			st.elem = make(map[string]bool)
			st.udpGroupActive = false
			st.tcpGroupActive = false
			st.sctpActive = false
		}
		return
	}

	if t == "all" {
		if include {
			for _, p := range udpViable {
				st.elem[p] = true
			}
			for _, p := range tcpViable {
				st.elem[p] = true
			}
			for _, p := range ipViable {
				st.elem[p] = true
			}
			st.udpGroupActive = true
			st.tcpGroupActive = true
			st.sctpActive = true
		} else {
			st.elem = make(map[string]bool)
			st.udpGroupActive = false
			st.tcpGroupActive = false
			st.sctpActive = false
		}
		return
	}

	// Rejeita sufixo explícito da família oposta (ex.: gre6 em wan4; sit4 em wan6; ipip4 em wan6)
	if (strings.HasSuffix(t, opp) && t != "macsec") || (f == "4" && (t == "ip6tnl" || t == "ipip6")) || (f == "6" && t == "sit") {
		if include && warn != nil {
			warn(file, line, "protocols", fmt.Sprintf("protocol %q incompatible with family of %s", token, vtype))
		}
		return
	}

	// Grupos UDP / TCP / SCTP
	if t == "udp" || t == "udp"+f {
		if include {
			for _, p := range udpViable {
				st.elem[p] = true
			}
			st.udpGroupActive = true
		} else {
			for _, p := range udpViable {
				delete(st.elem, p)
			}
			st.udpGroupActive = false
		}
		return
	}
	if t == "tcp" || t == "tcp"+f {
		if include {
			for _, p := range tcpViable {
				st.elem[p] = true
			}
			st.tcpGroupActive = true
		} else {
			for _, p := range tcpViable {
				delete(st.elem, p)
			}
			st.tcpGroupActive = false
		}
		return
	}
	if t == "sctp" || t == "sctp"+f {
		st.sctpActive = include
		return
	}

	// Atalhos multi-transporte: openvpn e ipsec
	if t == "openvpn" || t == "openvpn"+f {
		uTok := "openvpn-udp" + f
		cTok := "openvpn-tcp" + f
		if include {
			st.elem[uTok] = true
			st.elem[cTok] = true
		} else {
			delete(st.elem, uTok)
			delete(st.elem, cTok)
			st.udpGroupActive = false
			st.tcpGroupActive = false
		}
		return
	}
	if t == "ipsec" || t == "ipsec"+f {
		espTok := "esp" + f
		nattTok := "ipsec-natt" + f
		if include {
			st.elem[nattTok] = true
			if ipMap[espTok] {
				st.elem[espTok] = true
			} else if warn != nil {
				warn(file, line, "protocols", fmt.Sprintf("protocol %q not viable on %s; keeping %s", espTok, vtype, nattTok))
			}
		} else {
			delete(st.elem, nattTok)
			delete(st.elem, espTok)
			st.udpGroupActive = false
		}
		return
	}

	// Normaliza protocolo elementar neutro para a família F
	var canon string
	switch t {
	case "wireguard", "wireguard" + f:
		canon = "wireguard" + f
	case "openvpn-udp", "openvpn-udp" + f:
		canon = "openvpn-udp" + f
	case "ipsec-natt", "ipsec-natt" + f:
		canon = "ipsec-natt" + f
	case "l2tp", "l2tp" + f:
		canon = "l2tp" + f
	case "vxlan", "vxlan" + f:
		canon = "vxlan" + f
	case "geneve", "geneve" + f:
		canon = "geneve" + f
	case "fou", "fou" + f:
		canon = "fou" + f
	case "gue", "gue" + f:
		canon = "gue" + f
	case "bareudp", "bareudp" + f:
		canon = "bareudp" + f
	case "vxlan-mcast", "vxlan-mcast" + f:
		canon = "vxlan-mcast" + f
	case "openvpn-tcp", "openvpn-tcp" + f:
		canon = "openvpn-tcp" + f
	case "ipip":
		if f == "4" {
			canon = "ipip4"
		} else {
			canon = "ip6tnl"
		}
	case "ipip4":
		canon = "ipip4"
	case "ipip6", "ip6tnl":
		canon = "ip6tnl"
	case "sit", "sit4":
		canon = "sit4"
	case "gre", "gre" + f:
		canon = "gre" + f
	case "gretap", "gretap" + f:
		canon = "gretap" + f
	case "erspan", "erspan" + f:
		canon = "erspan" + f
	case "eoip", "eoip" + f:
		canon = "eoip" + f
	case "esp", "esp" + f:
		canon = "esp" + f
	case "macsec":
		canon = "macsec"
	default:
		if warn != nil {
			warn(file, line, "protocols", fmt.Sprintf("unknown protocol %q ignored", token))
		}
		return
	}

	if include {
		if udpMap[canon] || canon == "openvpn-tcp"+f || ipMap[canon] {
			st.elem[canon] = true
		} else if warn != nil {
			warn(file, line, "protocols", fmt.Sprintf("protocol %q is not viable on %s (gateway=%q)", canon, vtype, gateway))
		}
	} else {
		delete(st.elem, canon)
		if udpMap[canon] {
			st.udpGroupActive = false
		}
		if canon == "openvpn-tcp"+f {
			st.tcpGroupActive = false
		}
	}
}

// NormalizeProtocols avalia e serializa canonicamente a expressão protocols para JSON.
func NormalizeProtocols(raw, vtype, gateway, file string, line int, warn ini.WarnFunc) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "all"
	}
	f := strconv.Itoa(Family(vtype))
	udpViable, _, ipViable, _ := viableElementary(vtype, gateway)

	st := &protoState{elem: make(map[string]bool)}
	for _, item := range strings.Split(trimmed, ",") {
		tok := strings.TrimSpace(item)
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			applyProtocolToken(st, tok[1:], false, vtype, gateway, file, line, warn)
		} else {
			applyProtocolToken(st, tok, true, vtype, gateway, file, line, warn)
		}
	}

	// Confere se todos os protocolos viáveis e grupos estão integralmente presentes -> "all"
	allUDP := st.udpGroupActive
	if allUDP {
		for _, p := range udpViable {
			if !st.elem[p] {
				allUDP = false
				break
			}
		}
	}
	allIP := true
	for _, p := range ipViable {
		if !st.elem[p] {
			allIP = false
			break
		}
	}
	if allUDP && st.tcpGroupActive && st.elem["openvpn-tcp"+f] && st.sctpActive && allIP {
		return "all"
	}

	var tokens []string
	if allUDP {
		tokens = append(tokens, "udp"+f)
	} else {
		for _, p := range udpViable {
			if st.elem[p] {
				tokens = append(tokens, p)
			}
		}
	}

	if st.tcpGroupActive && st.elem["openvpn-tcp"+f] {
		tokens = append(tokens, "tcp"+f)
	} else if st.elem["openvpn-tcp"+f] {
		tokens = append(tokens, "openvpn-tcp"+f)
	}

	if st.sctpActive {
		tokens = append(tokens, "sctp"+f)
	}

	for _, p := range ipViable {
		if st.elem[p] {
			tokens = append(tokens, p)
		}
	}

	if len(tokens) == 0 {
		if warn != nil && strings.ToLower(trimmed) != "none" {
			warn(file, line, "protocols", "no viable protocols remained; defaulting to none")
		}
		return "none"
	}
	sort.Strings(tokens)
	return strings.Join(tokens, ",")
}

// ExpandProtocols expande v.Protocols no conjunto completo de tokens elementares autorizados.
func ExpandProtocols(v VLink) map[string]bool {
	out := make(map[string]bool)
	if v.Protocols == "none" || v.Protocols == "" {
		return out
	}
	f := strconv.Itoa(Family(v.Type))
	udpViable, tcpViable, ipViable, _ := viableElementary(v.Type, v.Gateway)
	if v.Protocols == "all" {
		for _, p := range udpViable {
			out[p] = true
		}
		for _, p := range tcpViable {
			out[p] = true
		}
		for _, p := range ipViable {
			out[p] = true
		}
		out["sctp"+f] = true
		return out
	}
	for _, tok := range strings.Split(v.Protocols, ",") {
		t := strings.TrimSpace(tok)
		switch t {
		case "udp" + f:
			for _, p := range udpViable {
				out[p] = true
			}
		case "tcp" + f:
			for _, p := range tcpViable {
				out[p] = true
			}
		default:
			if t != "" {
				out[t] = true
			}
		}
	}
	return out
}

// ParseVLink carrega e resolve um único VLink seguindo estritamente os passos 1..12 da seção 6.
func ParseVLink(filename, name string, data []byte, persistUUID bool, warn ini.WarnFunc) (VLink, error) {
	if !ValidName(name) {
		return VLink{}, fmt.Errorf("invalid vlink name %q", name)
	}
	doc := ini.Parse(filename, data, warn)
	for _, e := range doc.Entries {
		if !knownVLinkKeys[e.Key] && warn != nil {
			warn(filename, e.Line, e.Key, "unknown or read-only vlink variable ignored")
		}
	}

	v := VLink{Name: name}

	// Passo 2: type (se ausente/inválido, infere wan6 se local bruto for CIDR IPv6 válido, senão wan4)
	inferredType := "wan4"
	for _, e := range doc.Values("local") {
		if _, _, ok := ParseCIDR(e.Value, 6); ok {
			inferredType = "wan6"
		} else if _, _, ok4 := ParseCIDR(e.Value, 4); ok4 {
			inferredType = "wan4"
		}
	}
	v.Type = inferredType
	for _, e := range doc.Values("type") {
		cand := strings.ToLower(strings.TrimSpace(e.Value))
		if _, ok := validTypes[cand]; ok {
			v.Type = cand
		} else if warn != nil {
			warn(filename, e.Line, "type", fmt.Sprintf("invalid type %q", e.Value))
		}
	}
	fam := Family(v.Type)
	isNAT := v.Type == "nat4" || v.Type == "nat6"
	isLAN := v.Type == "lan4" || v.Type == "lan6"
	isLoopback := v.Type == "loopback4" || v.Type == "loopback6"
	isDNAT := v.Type == "dnat4" || v.Type == "dnat6"

	// Passo 3: uuid
	for _, e := range doc.Values("uuid") {
		if u, ok := ini.ParseCanonicalUUIDv7(e.Value); ok {
			v.UUID = u
		} else if warn != nil {
			warn(filename, e.Line, "uuid", fmt.Sprintf("invalid UUIDv7 %q", e.Value))
		}
	}
	if v.UUID == "" {
		v.UUID = ini.NewUUIDv7()
		if warn != nil {
			warn(filename, 0, "uuid", "missing or invalid uuid; generated new UUIDv7 Level3")
		}
		if persistUUID && filename != "" && !strings.HasPrefix(filename, "kvsync:") {
			_ = ini.UpsertKeyInFile(filename, "uuid", v.UUID, 0o755, 0o644)
		}
	}

	// Passo 4: independentes
	v.Status = "on"
	for _, e := range doc.Values("status") {
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "on":
			v.Status = "on"
		case "off":
			v.Status = "off"
		default:
			if warn != nil {
				warn(filename, e.Line, "status", fmt.Sprintf("invalid status %q", e.Value))
			}
		}
	}

	v.Group = "default"
	for _, e := range doc.Values("group") {
		cand := strings.TrimSpace(e.Value)
		if reGroup.MatchString(cand) {
			v.Group = cand
		} else if warn != nil {
			warn(filename, e.Line, "group", fmt.Sprintf("invalid group %q", e.Value))
		}
	}

	v.Provider = ""
	for _, e := range doc.Values("provider") {
		cand := strings.ToLower(strings.TrimSpace(e.Value))
		if cand == "" {
			v.Provider = ""
		} else if reNetOrProv.MatchString(cand) {
			v.Provider = cand
		} else if warn != nil {
			warn(filename, e.Line, "provider", fmt.Sprintf("invalid provider %q", e.Value))
		}
	}

	v.Description = ""
	for _, e := range doc.Values("description") {
		if len(e.Value) <= 255 && !ini.HasControlChars(e.Value) && utf8.ValidString(e.Value) {
			v.Description = e.Value
		} else if warn != nil {
			warn(filename, e.Line, "description", "invalid description")
		}
	}

	v.Interface = ""
	for _, e := range doc.Values("interface") {
		cand := strings.TrimSpace(e.Value)
		if cand == "" || reIface.MatchString(cand) {
			v.Interface = cand
		} else if warn != nil {
			warn(filename, e.Line, "interface", fmt.Sprintf("invalid interface %q", e.Value))
		}
	}

	v.Trusted = false
	for _, e := range doc.Values("trusted") {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			v.Trusted = b
		} else if warn != nil {
			warn(filename, e.Line, "trusted", fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}

	v.BWUp = 0
	for _, e := range doc.Values("bw_up") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= 0 && n <= 10000000 {
			v.BWUp = n
		} else if warn != nil {
			warn(filename, e.Line, "bw_up", fmt.Sprintf("invalid bw_up %q", e.Value))
		}
	}

	v.BWDown = 0
	for _, e := range doc.Values("bw_down") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= 0 && n <= 10000000 {
			v.BWDown = n
		} else if warn != nil {
			warn(filename, e.Line, "bw_down", fmt.Sprintf("invalid bw_down %q", e.Value))
		}
	}

	v.UDPSPorts = ""
	for _, e := range doc.Values("udp_sports") {
		if expr, _, ok := ParsePortExpr(e.Value); ok {
			v.UDPSPorts = expr
		} else if warn != nil {
			warn(filename, e.Line, "udp_sports", fmt.Sprintf("invalid port expr %q", e.Value))
		}
	}

	v.TCPSPorts = ""
	for _, e := range doc.Values("tcp_sports") {
		if expr, _, ok := ParsePortExpr(e.Value); ok {
			v.TCPSPorts = expr
		} else if warn != nil {
			warn(filename, e.Line, "tcp_sports", fmt.Sprintf("invalid port expr %q", e.Value))
		}
	}

	// Passo 5: mtu
	minMTU := 576
	if fam == 6 {
		minMTU = 1280
	}
	v.MTU = 1500
	for _, e := range doc.Values("mtu") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= minMTU && n <= 9216 {
			v.MTU = n
		} else if warn != nil {
			warn(filename, e.Line, "mtu", fmt.Sprintf("invalid mtu %q for family %d", e.Value, fam))
		}
	}

	// Passo 6: network
	if isLAN {
		v.Network = "lan"
	} else {
		v.Network = "internet"
	}
	for _, e := range doc.Values("network") {
		cand := strings.TrimSpace(e.Value)
		if reNetOrProv.MatchString(cand) {
			v.Network = cand
		} else if warn != nil {
			warn(filename, e.Line, "network", fmt.Sprintf("invalid network %q", e.Value))
		}
	}

	// Passo 7: direction
	if isNAT {
		v.Direction = "outbound"
		for _, e := range doc.Values("direction") {
			if strings.ToLower(strings.TrimSpace(e.Value)) != "outbound" && warn != nil {
				warn(filename, e.Line, "direction", fmt.Sprintf("type %s forces direction=outbound (ignoring %q)", v.Type, e.Value))
			}
		}
	} else {
		v.Direction = "both"
		for _, e := range doc.Values("direction") {
			switch strings.ToLower(strings.TrimSpace(e.Value)) {
			case "both", "outbound", "inbound":
				v.Direction = strings.ToLower(strings.TrimSpace(e.Value))
			default:
				if warn != nil {
					warn(filename, e.Line, "direction", fmt.Sprintf("invalid direction %q", e.Value))
				}
			}
		}
	}

	// Passo 8: udp_dports e tcp_dports
	if isNAT || v.Direction == "outbound" {
		v.UDPDPorts = ""
		for _, e := range doc.Values("udp_dports") {
			if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "udp_dports", "udp_dports forced empty on outbound/nat vlink")
			}
		}
		v.TCPDPorts = ""
		for _, e := range doc.Values("tcp_dports") {
			if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "tcp_dports", "tcp_dports forced empty on outbound/nat vlink")
			}
		}
	} else {
		for _, e := range doc.Values("udp_dports") {
			if expr, _, ok := ParsePortExpr(e.Value); ok {
				v.UDPDPorts = expr
			} else if warn != nil {
				warn(filename, e.Line, "udp_dports", fmt.Sprintf("invalid port expr %q", e.Value))
			}
		}
		for _, e := range doc.Values("tcp_dports") {
			if expr, _, ok := ParsePortExpr(e.Value); ok {
				v.TCPDPorts = expr
			} else if warn != nil {
				warn(filename, e.Line, "tcp_dports", fmt.Sprintf("invalid port expr %q", e.Value))
			}
		}
	}

	// Passo 9: local e gateway
	localIP := ""
	for _, e := range doc.Values("local") {
		if cidr, ipStr, ok := ParseCIDR(e.Value, fam); ok {
			v.Local = cidr
			localIP = ipStr
		} else if warn != nil {
			warn(filename, e.Line, "local", fmt.Sprintf("invalid CIDR %q for family %d", e.Value, fam))
		}
	}
	for _, e := range doc.Values("gateway") {
		if strings.TrimSpace(e.Value) == "" {
			v.Gateway = ""
		} else if ipStr, ok := ParsePureIP(e.Value, fam); ok {
			v.Gateway = ipStr
		} else if warn != nil {
			warn(filename, e.Line, "gateway", fmt.Sprintf("invalid gateway IP %q", e.Value))
		}
	}

	// Passo 10: bind
	defaultBind := localIP
	if isLoopback {
		defaultBind = ""
	}
	v.Bind = defaultBind
	for _, e := range doc.Values("bind") {
		if ipStr, ok := ParsePureIP(e.Value, fam); ok {
			v.Bind = ipStr
		} else if warn != nil {
			warn(filename, e.Line, "bind", fmt.Sprintf("invalid bind IP %q", e.Value))
		}
	}

	// Passo 11: endpoint
	if isNAT {
		v.Endpoint = ""
		for _, e := range doc.Values("endpoint") {
			if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "endpoint", fmt.Sprintf("type %s forces endpoint=\"\" (ignoring %q)", v.Type, e.Value))
			}
		}
	} else {
		defaultEndpoint := v.Bind
		if v.Direction == "outbound" || isDNAT {
			defaultEndpoint = ""
		}
		v.Endpoint = defaultEndpoint
		for _, e := range doc.Values("endpoint") {
			if ipStr, ok := ParsePureIP(e.Value, fam); ok {
				v.Endpoint = ipStr
			} else if warn != nil {
				warn(filename, e.Line, "endpoint", fmt.Sprintf("invalid endpoint IP %q", e.Value))
			}
		}
	}

	// Passo 12: protocols
	v.Protocols = "all"
	if rawProto, line, ok := doc.LastRaw("protocols"); ok {
		v.Protocols = NormalizeProtocols(rawProto, v.Type, v.Gateway, filename, line, warn)
	}

	return v, nil
}

// LoadVLinksDir carrega /etc/railapp/vlinks/*.ini em ordem lexicográfica de name.
func LoadVLinksDir(dir string, persistUUID bool, warn ini.WarnFunc) (map[string]VLink, error) {
	if dir == "" {
		dir = DefaultVLinksDir
	}
	out := make(map[string]VLink)
	files, err := ini.ListINIFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		base := strings.TrimSuffix(filepath.Base(path), ".ini")
		if !ValidName(base) {
			if warn != nil {
				warn(path, 0, "name", fmt.Sprintf("ignoring vlink file with invalid name %q", filepath.Base(path)))
			}
			continue
		}
		data, rErr := os.ReadFile(path)
		if rErr != nil {
			if warn != nil {
				warn(path, 0, "", fmt.Sprintf("read error: %v", rErr))
			}
			continue
		}
		vl, pErr := ParseVLink(path, base, data, persistUUID, warn)
		if pErr != nil {
			continue
		}
		out[base] = vl
	}
	return out, nil
}

// IsEligible verifica a elegibilidade operacional individual do vlink (seção 8.1).
func IsEligible(v VLink) bool {
	if v.Status != "on" {
		return false
	}
	if _, ok := ini.ParseCanonicalUUIDv7(v.UUID); !ok {
		return false
	}
	if v.Local == "" || v.Bind == "" {
		return false
	}
	if (v.Direction == "both" || v.Direction == "inbound") && v.Endpoint == "" {
		return false
	}
	isLAN := v.Type == "lan4" || v.Type == "lan6"
	if v.Protocols == "none" && !isLAN {
		return false
	}
	return true
}

// AreCompatible verifica a compatibilidade de par (A, B) entre dois servidores (seção 8.2).
func AreCompatible(a, b VLink) bool {
	if !IsEligible(a) || !IsEligible(b) {
		return false
	}
	if Family(a.Type) != Family(b.Type) {
		return false
	}
	if a.Network == "" || a.Network != b.Network {
		return false
	}
	aInit := (a.Direction == "both" || a.Direction == "outbound") &&
		(b.Direction == "both" || b.Direction == "inbound") && b.Endpoint != ""
	bInit := (b.Direction == "both" || b.Direction == "outbound") &&
		(a.Direction == "both" || a.Direction == "inbound") && a.Endpoint != ""
	if !aInit && !bInit {
		return false
	}

	// Exceção de adjacência direta L2/L3 em lan4/lan6
	if (a.Type == "lan4" && b.Type == "lan4") || (a.Type == "lan6" && b.Type == "lan6") {
		if a.Protocols == "none" || b.Protocols == "none" {
			return true
		}
	}

	pa := ExpandProtocols(a)
	pb := ExpandProtocols(b)
	for k := range pa {
		if pb[k] {
			return true
		}
	}
	return false
}

// ComputeSlots retorna os mapas name -> slot ("a".."z") por família IP (4 e 6),
// ordenando todos os vlinks inventariados (inclusive status=="off") por uuid crescente (desempate por name).
func ComputeSlots(all map[string]VLink) (slots4 map[string]string, slots6 map[string]string) {
	slots4 = make(map[string]string)
	slots6 = make(map[string]string)
	var v4, v6 []VLink
	for _, v := range all {
		if Family(v.Type) == 6 {
			v6 = append(v6, v)
		} else {
			v4 = append(v4, v)
		}
	}
	lessFn := func(s []VLink) func(i, j int) bool {
		return func(i, j int) bool {
			if s[i].UUID != s[j].UUID {
				return s[i].UUID < s[j].UUID
			}
			return s[i].Name < s[j].Name
		}
	}
	sort.Slice(v4, lessFn(v4))
	sort.Slice(v6, lessFn(v6))
	for i, v := range v4 {
		if i < 26 {
			slots4[v.Name] = string(rune('a' + i))
		}
	}
	for i, v := range v6 {
		if i < 26 {
			slots6[v.Name] = string(rune('a' + i))
		}
	}
	return slots4, slots6
}

// FormatINI serializa um VLink para o formato .ini plano determinístico.
func FormatINI(v VLink) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "uuid=%s\n", v.UUID)
	fmt.Fprintf(&b, "status=%s\n", v.Status)
	fmt.Fprintf(&b, "type=%s\n", v.Type)
	fmt.Fprintf(&b, "network=%s\n", v.Network)
	fmt.Fprintf(&b, "direction=%s\n", v.Direction)
	if v.Trusted {
		b.WriteString("trusted=true\n")
	} else {
		b.WriteString("trusted=false\n")
	}
	fmt.Fprintf(&b, "group=%s\n", v.Group)
	if v.Provider != "" {
		fmt.Fprintf(&b, "provider=%s\n", v.Provider)
	}
	if v.Description != "" {
		fmt.Fprintf(&b, "description=%s\n", v.Description)
	}
	fmt.Fprintf(&b, "interface=%s\n", v.Interface)
	fmt.Fprintf(&b, "mtu=%d\n", v.MTU)
	if v.BWUp > 0 {
		fmt.Fprintf(&b, "bw_up=%d\n", v.BWUp)
	}
	if v.BWDown > 0 {
		fmt.Fprintf(&b, "bw_down=%d\n", v.BWDown)
	}
	fmt.Fprintf(&b, "local=%s\n", v.Local)
	if v.Gateway != "" {
		fmt.Fprintf(&b, "gateway=%s\n", v.Gateway)
	}
	if v.Bind != "" {
		fmt.Fprintf(&b, "bind=%s\n", v.Bind)
	}
	if v.Endpoint != "" {
		fmt.Fprintf(&b, "endpoint=%s\n", v.Endpoint)
	}
	fmt.Fprintf(&b, "protocols=%s\n", v.Protocols)
	if v.UDPSPorts != "" {
		fmt.Fprintf(&b, "udp_sports=%s\n", v.UDPSPorts)
	}
	if v.UDPDPorts != "" {
		fmt.Fprintf(&b, "udp_dports=%s\n", v.UDPDPorts)
	}
	if v.TCPSPorts != "" {
		fmt.Fprintf(&b, "tcp_sports=%s\n", v.TCPSPorts)
	}
	if v.TCPDPorts != "" {
		fmt.Fprintf(&b, "tcp_dports=%s\n", v.TCPDPorts)
	}
	return []byte(b.String())
}

// WriteVLinkINI grava atomicamente /etc/railapp/vlinks/<name>.ini (0644).
func WriteVLinkINI(dir string, v VLink) error {
	if dir == "" {
		dir = DefaultVLinksDir
	}
	if !ValidName(v.Name) {
		return fmt.Errorf("invalid vlink name %q", v.Name)
	}
	return ini.WriteFileAtomic(filepath.Join(dir, v.Name+".ini"), 0o755, 0o644, FormatINI(v))
}
