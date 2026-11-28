package tunnels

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
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

const DefaultTunnelsDir = "/etc/railapp/tunnels"

type typeSpec struct {
	Prefix    string
	Type      string
	Kind      string
	Family    int // 0 para macsec (4 ou 6 dinâmico)
	Layer     string
	Encrypted bool
	UsesPorts string // "", "udp", "tcp"
}

var catalog = []typeSpec{
	{"lan", "direct4", "p2p", 4, "native", false, ""},
	{"lax", "direct6", "p2p", 6, "native", false, ""},
	{"wge", "wireguard4", "p2p", 4, "l3", true, "udp"},
	{"wgx", "wireguard6", "p2p", 6, "l3", true, "udp"},
	{"gre", "gre4", "p2p", 4, "l3", false, ""},
	{"grx", "gre6", "p2p", 6, "l3", false, ""},
	{"gee", "gretap4", "p2p", 4, "l2", false, ""},
	{"gex", "gretap6", "p2p", 6, "l2", false, ""},
	{"ipi", "ipip4", "p2p", 4, "l3", false, ""},
	{"ipx", "ip6tnl", "p2p", 6, "l3", false, ""},
	{"sit", "sit4", "p2p", 4, "l3", false, ""},
	{"vxl", "vxlan4", "p2p", 4, "l2", false, "udp"},
	{"vxx", "vxlan6", "p2p", 6, "l2", false, "udp"},
	{"vxm", "vxlan-mcast4", "mcast", 4, "l2", false, "udp"},
	{"vmx", "vxlan-mcast6", "mcast", 6, "l2", false, "udp"},
	{"gnv", "geneve4", "p2p", 4, "l2", false, "udp"},
	{"gnx", "geneve6", "p2p", 6, "l2", false, "udp"},
	{"fou", "fou4", "p2p", 4, "l3", false, "udp"},
	{"fox", "fou6", "p2p", 6, "l3", false, "udp"},
	{"gue", "gue4", "p2p", 4, "l3", false, "udp"},
	{"gux", "gue6", "p2p", 6, "l3", false, "udp"},
	{"bud", "bareudp4", "p2p", 4, "l3", false, "udp"},
	{"bux", "bareudp6", "p2p", 6, "l3", false, "udp"},
	{"eoi", "eoip4", "p2p", 4, "l2", false, ""},
	{"eox", "eoip6", "p2p", 6, "l2", false, ""},
	{"ers", "erspan4", "p2p", 4, "l2", false, ""},
	{"erx", "erspan6", "p2p", 6, "l2", false, ""},
	{"esp", "esp4", "p2p", 4, "l3", true, ""},
	{"esx", "esp6", "p2p", 6, "l3", true, ""},
	{"isn", "ipsec-natt4", "p2p", 4, "l3", true, "udp"},
	{"isx", "ipsec-natt6", "p2p", 6, "l3", true, "udp"},
	{"ovu", "openvpn-udp4", "p2p", 4, "l3", true, "udp"},
	{"ovx", "openvpn-udp6", "p2p", 6, "l3", true, "udp"},
	{"ovt", "openvpn-tcp4", "p2p", 4, "l3", true, "tcp"},
	{"otx", "openvpn-tcp6", "p2p", 6, "l3", true, "tcp"},
	{"l2t", "l2tp4", "p2p", 4, "l2", false, "udp"},
	{"l2x", "l2tp6", "p2p", 6, "l2", false, "udp"},
	{"mcs", "macsec", "p2p", 0, "l2", true, ""},
}

var (
	typeByPrefix = map[string]typeSpec{}
	typeByName   = map[string]typeSpec{}

	reP2PName   = regexp.MustCompile(`^(lan|lax|wge|wgx|gre|grx|gee|gex|ipi|ipx|sit|vxl|vxx|gnv|gnx|fou|fox|gue|gux|bud|bux|eoi|eox|ers|erx|esp|esx|isn|isx|ovu|ovx|ovt|otx|l2t|l2x|mcs)-((?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2}))([a-z])-((?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2}))([a-z])$`)
	reMcastName = regexp.MustCompile(`^(vxm|vmx)-([1-9][0-9]{0,7})$`)
	reNetDomain = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	reTunGroup  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	reTunIface  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,15}$`)
)

func init() {
	for _, s := range catalog {
		typeByPrefix[s.Prefix] = s
		typeByName[s.Type] = s
	}
}

// PrefixForType devolve o prefixo de 3 letras do tipo canônico de túnel.
func PrefixForType(ttype string) (string, bool) {
	s, ok := typeByName[ttype]
	if !ok {
		return "", false
	}
	return s.Prefix, true
}

// Tunnel representa exatamente as 65 propriedades de raiz do manifesto de túnel (sem null).
type Tunnel struct {
	Name        string         `json:"name"`
	UUID        string         `json:"uuid"`
	Status      string         `json:"status"`
	Kind        string         `json:"kind"`
	Prefix      string         `json:"prefix"`
	Type        string         `json:"type"`
	Family      int            `json:"family"`
	Layer       string         `json:"layer"`
	Encrypted   bool           `json:"encrypted"`
	TrustedPath bool           `json:"trusted_path"`
	Network     string         `json:"network"`
	Description string         `json:"description"`
	TunnelID    int            `json:"tunnel_id"`
	PathMTU     int            `json:"path_mtu"`
	Overhead    int            `json:"overhead"`
	MTU         int            `json:"mtu"`
	TTL         int            `json:"ttl"`
	DF          string         `json:"df"`
	Keepalive   int            `json:"keepalive"`
	OSPFv2      bool           `json:"ospfv2"`
	OSPFv3      bool           `json:"ospfv3"`
	BGP         bool           `json:"bgp"`
	ASRVID      string         `json:"a_srvid"`
	ASlot       string         `json:"a_slot"`
	ACRID       string         `json:"a_crid"`
	AVLink      string         `json:"a_vlink"`
	AVLinkUUID  string         `json:"a_vlink_uuid"`
	AVLinkType  string         `json:"a_vlink_type"`
	ADirection  string         `json:"a_direction"`
	ATrusted    bool           `json:"a_trusted"`
	AGroup      string         `json:"a_group"`
	AInterface  string         `json:"a_interface"`
	AMTU        int            `json:"a_mtu"`
	ABWUp       int            `json:"a_bw_up"`
	ABWDown     int            `json:"a_bw_down"`
	ALocal      string         `json:"a_local"`
	AGateway    string         `json:"a_gateway"`
	ABind       string         `json:"a_bind"`
	AEndpoint   string         `json:"a_endpoint"`
	APort       int            `json:"a_port"`
	AIPv4       string         `json:"a_ipv4"`
	AIPv6       string         `json:"a_ipv6"`
	ALLv6       string         `json:"a_llv6"`
	BSRVID      string         `json:"b_srvid"`
	BSlot       string         `json:"b_slot"`
	BCRID       string         `json:"b_crid"`
	BVLink      string         `json:"b_vlink"`
	BVLinkUUID  string         `json:"b_vlink_uuid"`
	BVLinkType  string         `json:"b_vlink_type"`
	BDirection  string         `json:"b_direction"`
	BTrusted    bool           `json:"b_trusted"`
	BGroup      string         `json:"b_group"`
	BInterface  string         `json:"b_interface"`
	BMTU        int            `json:"b_mtu"`
	BBWUp       int            `json:"b_bw_up"`
	BBWDown     int            `json:"b_bw_down"`
	BLocal      string         `json:"b_local"`
	BGateway    string         `json:"b_gateway"`
	BBind       string         `json:"b_bind"`
	BEndpoint   string         `json:"b_endpoint"`
	BPort       int            `json:"b_port"`
	BIPv4       string         `json:"b_ipv4"`
	BIPv6       string         `json:"b_ipv6"`
	BLLv6       string         `json:"b_llv6"`
	Params      map[string]any `json:"params"`
}

// ComputeTunnelIPAM calcula os endereços determinísticos IPv4 /30, IPv6 ULA /126 e IPv6 link-local /64
// a partir de tunnel_id (1..16127).
func ComputeTunnelIPAM(tunnelID int) (a4, b4, a6, b6, all6, bll6 string) {
	if tunnelID < 1 || tunnelID > 16127 {
		return "", "", "", "", "", ""
	}
	va := (tunnelID << 2) | 1
	vb := (tunnelID << 2) | 2
	a4 = fmt.Sprintf("169.254.%d.%d/30", va/256, va%256)
	b4 = fmt.Sprintf("169.254.%d.%d/30", vb/256, vb%256)
	h := fmt.Sprintf("%x", tunnelID)
	a6 = fmt.Sprintf("fd00:169:254::%s:1/126", h)
	b6 = fmt.Sprintf("fd00:169:254::%s:2/126", h)
	all6 = fmt.Sprintf("fe80::169:254:%s:1/64", h)
	bll6 = fmt.Sprintf("fe80::169:254:%s:2/64", h)
	return a4, b4, a6, b6, all6, bll6
}

// CalculateOverhead calcula exatamente os bytes de cabeçalho externo (seção 4.2).
func CalculateOverhead(ttype string, params map[string]any) int {
	encap := asInt(params["encaplimit"])
	greExtra := func() int {
		x := 0
		if asUint64(params["gre_key"]) > 0 {
			x += 4
		}
		if asBool(params["gre_csum"]) {
			x += 4
		}
		if asBool(params["gre_seq"]) {
			x += 4
		}
		return x
	}

	switch ttype {
	case "direct4", "direct6":
		return 0
	case "ipip4", "sit4":
		return 20
	case "ip6tnl":
		if encap == -1 {
			return 40
		}
		return 48
	case "gre4":
		return 24 + greExtra()
	case "gre6":
		base := 52
		if encap == -1 {
			base = 44
		}
		return base + greExtra()
	case "gretap4":
		return 38 + greExtra()
	case "gretap6":
		base := 66
		if encap == -1 {
			base = 58
		}
		return base + greExtra()
	case "erspan4":
		if asInt(params["erspan_ver"]) == 2 {
			return 58
		}
		return 54
	case "erspan6":
		base := 82
		if asInt(params["erspan_ver"]) == 2 {
			base = 86
		}
		if encap == -1 {
			base -= 8
		}
		return base
	case "eoip4":
		return 42
	case "eoip6":
		if encap == -1 {
			return 62
		}
		return 70
	case "vxlan4", "vxlan-mcast4":
		return 50
	case "vxlan6", "vxlan-mcast6":
		return 70
	case "geneve4":
		return 50 + asInt(params["geneve_opts_len"])
	case "geneve6":
		return 70 + asInt(params["geneve_opts_len"])
	case "fou4", "fou6", "gue4", "gue6":
		outer := 28
		switch ttype {
		case "gue4":
			outer = 32
		case "fou6":
			outer = 56
			if encap == -1 {
				outer = 48
			}
		case "gue6":
			outer = 60
			if encap == -1 {
				outer = 52
			}
		}
		inner := 0
		switch asString(params["fou_proto"]) {
		case "gre":
			inner = 4 + greExtra()
		case "gretap":
			inner = 18 + greExtra()
		}
		return outer + inner
	case "bareudp4":
		return 28
	case "bareudp6":
		return 48
	case "wireguard4":
		return 60
	case "wireguard6":
		return 80
	case "esp4", "esp6", "ipsec-natt4", "ipsec-natt6":
		base := 56
		switch ttype {
		case "esp6":
			base = 76
		case "ipsec-natt4":
			base = 64
		case "ipsec-natt6":
			base = 84
		}
		if asString(params["ipsec_cipher"]) == "aes-256-cbc-sha256" {
			base += 20
		}
		return base
	case "openvpn-udp4":
		return 56
	case "openvpn-udp6":
		return 76
	case "openvpn-tcp4":
		return 80
	case "openvpn-tcp6":
		return 100
	case "l2tp4", "l2tp6":
		base := 54
		if ttype == "l2tp6" {
			base = 74
		}
		ca := len(asString(params["a_l2tp_cookie"])) / 2
		cb := len(asString(params["b_l2tp_cookie"])) / 2
		if cb > ca {
			ca = cb
		}
		return base + ca
	case "macsec":
		if asBool(params["send_sci"]) {
			return 32
		}
		return 24
	}
	return 0
}

// ParseTunnelName valida o nome estrutural de um túnel (p2p ou mcast) e extrai seus metadados.
func ParseTunnelName(name string) (spec typeSpec, aSRVID, aSlot, bSRVID, bSlot string, mcastVNI int, err error) {
	if m := reP2PName.FindStringSubmatch(name); m != nil {
		pfx := m[1]
		aSRVID, aSlot = m[2], m[3]
		bSRVID, bSlot = m[4], m[5]
		if aSRVID >= bSRVID {
			return typeSpec{}, "", "", "", "", 0, fmt.Errorf("invalid p2p tunnel name %q: a_srvid (%s) must be < b_srvid (%s)", name, aSRVID, bSRVID)
		}
		return typeByPrefix[pfx], aSRVID, aSlot, bSRVID, bSlot, 0, nil
	}
	if m := reMcastName.FindStringSubmatch(name); m != nil {
		pfx := m[1]
		vni, convErr := strconv.Atoi(m[2])
		if convErr != nil || vni < 1 || vni > 16777215 {
			return typeSpec{}, "", "", "", "", 0, fmt.Errorf("invalid mcast tunnel name %q: vni out of range 1..16777215", name)
		}
		return typeByPrefix[pfx], "", "", "", "", vni, nil
	}
	return typeSpec{}, "", "", "", "", 0, fmt.Errorf("invalid tunnel name %q", name)
}

type sideFields struct {
	crid      string
	vlink     string
	vlinkUUID string
	vlinkType string
	direction string
	trusted   bool
	group     string
	iface     string
	mtu       int
	bwUp      int
	bwDown    int
	local     string
	gateway   string
	bind      string
	endpoint  string
	port      int
}

func resolveSide(doc *ini.Document, pfx string, ttype string, family int, warn ini.WarnFunc) sideFields {
	var s sideFields
	fStr := strconv.Itoa(family)

	defVType := "wan" + fStr
	if ttype == "direct4" || ttype == "direct6" || ttype == "macsec" {
		defVType = "lan" + fStr
	}
	s.vlinkType = defVType
	for _, e := range doc.Values(pfx + "vlink_type") {
		cand := strings.ToLower(strings.TrimSpace(e.Value))
		switch cand {
		case "wan" + fStr, "loopback" + fStr, "dnat" + fStr, "nat" + fStr, "lan" + fStr:
			s.vlinkType = cand
		default:
			if warn != nil {
				warn(doc.File, e.Line, pfx+"vlink_type", fmt.Sprintf("invalid %svlink_type %q for family %d", pfx, e.Value, family))
			}
		}
	}
	isNAT := s.vlinkType == "nat4" || s.vlinkType == "nat6"
	isLoop := s.vlinkType == "loopback4" || s.vlinkType == "loopback6"
	isDNAT := s.vlinkType == "dnat4" || s.vlinkType == "dnat6"

	for _, e := range doc.Values(pfx + "crid") {
		if strings.TrimSpace(e.Value) == "" {
			s.crid = ""
		} else if c, ok := ini.NormalizeCRIDINI(e.Value); ok {
			s.crid = c
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"crid", fmt.Sprintf("invalid crid %q", e.Value))
		}
	}

	for _, e := range doc.Values(pfx + "vlink") {
		cand := strings.TrimSpace(e.Value)
		if cand == "" || vlinks.ValidName(cand) {
			s.vlink = cand
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"vlink", fmt.Sprintf("invalid vlink name %q", e.Value))
		}
	}

	for _, e := range doc.Values(pfx + "vlink_uuid") {
		cand := strings.TrimSpace(e.Value)
		if cand == "" {
			s.vlinkUUID = ""
		} else if u, ok := ini.ParseCanonicalUUIDv7(cand); ok {
			s.vlinkUUID = u
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"vlink_uuid", fmt.Sprintf("invalid UUIDv7 %q", e.Value))
		}
	}

	for _, e := range doc.Values(pfx + "trusted") {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			s.trusted = b
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"trusted", fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}

	s.group = "default"
	for _, e := range doc.Values(pfx + "group") {
		cand := strings.TrimSpace(e.Value)
		if reTunGroup.MatchString(cand) {
			s.group = cand
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"group", fmt.Sprintf("invalid group %q", e.Value))
		}
	}

	for _, e := range doc.Values(pfx + "interface") {
		cand := strings.TrimSpace(e.Value)
		if cand == "" || reTunIface.MatchString(cand) {
			s.iface = cand
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"interface", fmt.Sprintf("invalid interface %q", e.Value))
		}
	}

	minMTU := 576
	if family == 6 {
		minMTU = 1280
	}
	s.mtu = 1500
	for _, e := range doc.Values(pfx + "mtu") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= minMTU && n <= 9216 {
			s.mtu = n
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"mtu", fmt.Sprintf("invalid mtu %q", e.Value))
		}
	}

	for _, e := range doc.Values(pfx + "bw_up") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= 0 && n <= 10000000 {
			s.bwUp = n
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"bw_up", fmt.Sprintf("invalid bw_up %q", e.Value))
		}
	}
	for _, e := range doc.Values(pfx + "bw_down") {
		n, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err == nil && n >= 0 && n <= 10000000 {
			s.bwDown = n
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"bw_down", fmt.Sprintf("invalid bw_down %q", e.Value))
		}
	}

	if isNAT {
		s.direction = "outbound"
		for _, e := range doc.Values(pfx + "direction") {
			if strings.ToLower(strings.TrimSpace(e.Value)) != "outbound" && warn != nil {
				warn(doc.File, e.Line, pfx+"direction", fmt.Sprintf("%s forces direction=outbound", s.vlinkType))
			}
		}
	} else {
		s.direction = "both"
		for _, e := range doc.Values(pfx + "direction") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "both" || cand == "outbound" || cand == "inbound" {
				s.direction = cand
			} else if warn != nil {
				warn(doc.File, e.Line, pfx+"direction", fmt.Sprintf("invalid direction %q", e.Value))
			}
		}
	}

	localIP := ""
	for _, e := range doc.Values(pfx + "local") {
		if strings.TrimSpace(e.Value) == "" {
			s.local = ""
			localIP = ""
		} else if cidr, ipStr, ok := vlinks.ParseCIDR(e.Value, family); ok {
			s.local = cidr
			localIP = ipStr
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"local", fmt.Sprintf("invalid CIDR %q", e.Value))
		}
	}
	for _, e := range doc.Values(pfx + "gateway") {
		if strings.TrimSpace(e.Value) == "" {
			s.gateway = ""
		} else if ipStr, ok := vlinks.ParsePureIP(e.Value, family); ok {
			s.gateway = ipStr
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"gateway", fmt.Sprintf("invalid gateway %q", e.Value))
		}
	}
	if isLoop {
		s.bind = ""
	} else {
		s.bind = localIP
	}
	for _, e := range doc.Values(pfx + "bind") {
		if strings.TrimSpace(e.Value) == "" {
			continue
		}
		if ipStr, ok := vlinks.ParsePureIP(e.Value, family); ok {
			s.bind = ipStr
		} else if warn != nil {
			warn(doc.File, e.Line, pfx+"bind", fmt.Sprintf("invalid bind %q", e.Value))
		}
	}

	if isNAT {
		s.endpoint = ""
		for _, e := range doc.Values(pfx + "endpoint") {
			if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(doc.File, e.Line, pfx+"endpoint", "endpoint forced empty on nat vlink")
			}
		}
	} else {
		if s.direction == "outbound" || isDNAT {
			s.endpoint = ""
		} else {
			s.endpoint = s.bind
		}
		for _, e := range doc.Values(pfx + "endpoint") {
			if strings.TrimSpace(e.Value) == "" {
				continue
			}
			if ipStr, ok := vlinks.ParsePureIP(e.Value, family); ok {
				s.endpoint = ipStr
			} else if warn != nil {
				warn(doc.File, e.Line, pfx+"endpoint", fmt.Sprintf("invalid endpoint %q", e.Value))
			}
		}
	}

	// Porta L4
	spec := typeByName[ttype]
	if spec.UsesPorts == "" {
		s.port = 0
		for _, e := range doc.Values(pfx + "port") {
			if strings.TrimSpace(e.Value) != "0" && strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(doc.File, e.Line, pfx+"port", fmt.Sprintf("port forced to 0 for %s", ttype))
			}
		}
	} else {
		defPort := 0
		switch ttype {
		case "vxlan4", "vxlan6":
			defPort = 4789
		case "geneve4", "geneve6":
			defPort = 6081
		case "bareudp4", "bareudp6":
			defPort = 6635
		case "ipsec-natt4", "ipsec-natt6":
			if !isNAT && s.direction != "outbound" {
				defPort = 4500
			}
		}
		s.port = defPort
		for _, e := range doc.Values(pfx + "port") {
			n, err := strconv.Atoi(strings.TrimSpace(e.Value))
			if err == nil && n >= 0 && n <= 65535 {
				s.port = n
			} else if warn != nil {
				warn(doc.File, e.Line, pfx+"port", fmt.Sprintf("invalid port %q", e.Value))
			}
		}
	}

	return s
}

func innerProtocolCapabilities(ttype string, params map[string]any) (allowIPv4, allowIPv6 bool) {
	switch ttype {
	case "direct4", "ipip4":
		return true, false
	case "direct6":
		return false, true
	case "vxlan-mcast4", "vxlan-mcast6":
		return false, false
	case "sit4":
		if asString(params["mode"]) == "ipip" {
			return true, false
		}
		return true, true
	case "ip6tnl":
		switch asString(params["mode"]) {
		case "ipip6":
			return true, false
		case "ip6ip6":
			return false, true
		default:
			return true, true
		}
	case "fou4", "fou6", "gue4", "gue6":
		switch asString(params["fou_proto"]) {
		case "ipip":
			return true, false
		case "sit", "ip6tnl":
			return false, true
		default:
			return true, true
		}
	case "bareudp4", "bareudp6":
		if asBool(params["multiprotocol"]) {
			return true, true
		}
		if asString(params["ethertype"]) == "ipv6" {
			return false, true
		}
		return true, false
	default:
		return true, true
	}
}

func parseLinkLocalCIDR6(raw string) (string, bool) {
	cidr, ipStr, ok := vlinks.ParseCIDR(raw, 6)
	if !ok {
		return "", false
	}
	addr, err := netip.ParseAddr(ipStr)
	if err != nil || !addr.IsLinkLocalUnicast() {
		return "", false
	}
	return cidr, true
}

// ParseTunnel carrega e resolve um arquivo /etc/railapp/tunnels/<name>.ini seguindo os passos 1..8 da seção 7.
func ParseTunnel(filename, name string, data []byte, persistUUID bool, warn ini.WarnFunc) (Tunnel, error) {
	spec, aSRVID, aSlot, bSRVID, bSlot, mcastVNI, err := ParseTunnelName(name)
	if err != nil {
		return Tunnel{}, err
	}
	doc := ini.Parse(filename, data, warn)

	t := Tunnel{
		Name:      name,
		Kind:      spec.Kind,
		Prefix:    spec.Prefix,
		Type:      spec.Type,
		Encrypted: spec.Encrypted,
		ASRVID:    aSRVID,
		ASlot:     aSlot,
		BSRVID:    bSRVID,
		BSlot:     bSlot,
		Params:    make(map[string]any),
	}

	// Notifica divergência caso variáveis somente-leitura tenham sido escritas com valor distinto
	if v, line, ok := doc.LastRaw("type"); ok && strings.ToLower(strings.TrimSpace(v)) != t.Type && warn != nil {
		warn(filename, line, "type", fmt.Sprintf("ignoring type=%q (derived %q from filename)", v, t.Type))
	}

	// Passo 2: uuid
	for _, e := range doc.Values("uuid") {
		if u, ok := ini.ParseCanonicalUUIDv7(e.Value); ok {
			t.UUID = u
		} else if warn != nil {
			warn(filename, e.Line, "uuid", fmt.Sprintf("invalid UUIDv7 %q", e.Value))
		}
	}
	if t.UUID == "" {
		t.UUID = ini.NewUUIDv7()
		if warn != nil {
			warn(filename, 0, "uuid", "missing or invalid uuid; generated new UUIDv7 Level3")
		}
		if persistUUID && filename != "" && !strings.HasPrefix(filename, "kvsync:") {
			_ = ini.UpsertKeyInFile(filename, "uuid", t.UUID, 0o700, 0o600)
		}
	}

	// Passo 3: family
	fam := spec.Family
	if t.Type == "macsec" {
		fam = 4
		if rawVT, _, ok := doc.LastRaw("a_vlink_type"); ok && strings.EqualFold(strings.TrimSpace(rawVT), "lan6") {
			fam = 6
		} else if rawLoc, _, ok2 := doc.LastRaw("a_local"); ok2 {
			if _, _, ok6 := vlinks.ParseCIDR(rawLoc, 6); ok6 {
				fam = 6
			}
		}
	}
	t.Family = fam

	// Passo 4: status, description, df, tunnel_id
	t.Status = "on"
	for _, e := range doc.Values("status") {
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "on":
			t.Status = "on"
		case "off":
			t.Status = "off"
		default:
			if warn != nil {
				warn(filename, e.Line, "status", fmt.Sprintf("invalid status %q", e.Value))
			}
		}
	}

	for _, e := range doc.Values("description") {
		if len(e.Value) <= 255 && !ini.HasControlChars(e.Value) && utf8.ValidString(e.Value) {
			t.Description = e.Value
		} else if warn != nil {
			warn(filename, e.Line, "description", "invalid description")
		}
	}

	t.DF = "unset"
	for _, e := range doc.Values("df") {
		cand := strings.ToLower(strings.TrimSpace(e.Value))
		switch cand {
		case "unset", "set", "clear", "inherit":
			t.DF = cand
		default:
			if warn != nil {
				warn(filename, e.Line, "df", fmt.Sprintf("invalid df %q", e.Value))
			}
		}
	}

	if t.Kind == "mcast" || t.Type == "direct4" || t.Type == "direct6" {
		t.TunnelID = 0
		for _, e := range doc.Values("tunnel_id") {
			if strings.TrimSpace(e.Value) != "0" && strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "tunnel_id", fmt.Sprintf("tunnel_id forced to 0 on %s", t.Type))
			}
		}
	} else {
		for _, e := range doc.Values("tunnel_id") {
			n, convErr := strconv.Atoi(strings.TrimSpace(e.Value))
			if convErr == nil && n >= 0 && n <= 16127 {
				t.TunnelID = n
			} else {
				t.TunnelID = 0
				if warn != nil {
					warn(filename, e.Line, "tunnel_id", fmt.Sprintf("invalid tunnel_id %q (valid 0..16127)", e.Value))
				}
			}
		}
	}

	// Passo 5: params e layer
	params, layer := resolveParams(doc, t.Type, t.Family, t.TunnelID, mcastVNI, warn)
	t.Params = params
	t.Layer = layer

	// Passo 6: ancoragem das pontas e network/trusted_path
	if t.Kind == "p2p" {
		sa := resolveSide(doc, "a_", t.Type, t.Family, warn)
		sb := resolveSide(doc, "b_", t.Type, t.Family, warn)
		t.ACRID, t.AVLink, t.AVLinkUUID, t.AVLinkType = sa.crid, sa.vlink, sa.vlinkUUID, sa.vlinkType
		t.ADirection, t.ATrusted, t.AGroup, t.AInterface = sa.direction, sa.trusted, sa.group, sa.iface
		t.AMTU, t.ABWUp, t.ABWDown = sa.mtu, sa.bwUp, sa.bwDown
		t.ALocal, t.AGateway, t.ABind, t.AEndpoint, t.APort = sa.local, sa.gateway, sa.bind, sa.endpoint, sa.port

		t.BCRID, t.BVLink, t.BVLinkUUID, t.BVLinkType = sb.crid, sb.vlink, sb.vlinkUUID, sb.vlinkType
		t.BDirection, t.BTrusted, t.BGroup, t.BInterface = sb.direction, sb.trusted, sb.group, sb.iface
		t.BMTU, t.BBWUp, t.BBWDown = sb.mtu, sb.bwUp, sb.bwDown
		t.BLocal, t.BGateway, t.BBind, t.BEndpoint, t.BPort = sb.local, sb.gateway, sb.bind, sb.endpoint, sb.port

		t.TrustedPath = t.ATrusted && t.BTrusted
		for _, e := range doc.Values("trusted_path") {
			if b, ok := ini.ParseBoolINI(e.Value); (!ok || b != t.TrustedPath) && warn != nil {
				warn(filename, e.Line, "trusted_path", "trusted_path is read-only on p2p tunnels")
			}
		}

		if strings.HasPrefix(t.Type, "openvpn-") && asString(t.Params["ovpn_role"]) == "auto" {
			if t.ADirection == "outbound" && (t.BDirection == "both" || t.BDirection == "inbound") {
				t.Params["ovpn_role"] = "b-server"
			} else {
				t.Params["ovpn_role"] = "a-server"
			}
		}
	} else {
		// mcast: a_* e b_* permanecem nos valores neutros ("", 0, false)
		for _, e := range doc.Values("trusted_path") {
			if b, ok := ini.ParseBoolINI(e.Value); ok {
				t.TrustedPath = b
			} else if warn != nil {
				warn(filename, e.Line, "trusted_path", fmt.Sprintf("invalid boolean %q", e.Value))
			}
		}
	}

	defNet := "internet"
	if t.Type == "direct4" || t.Type == "direct6" || t.Type == "macsec" || t.Kind == "mcast" || t.AVLinkType == "lan4" || t.AVLinkType == "lan6" {
		defNet = "lan"
	}
	t.Network = defNet
	for _, e := range doc.Values("network") {
		cand := strings.TrimSpace(e.Value)
		if reNetDomain.MatchString(cand) {
			t.Network = cand
		} else if warn != nil {
			warn(filename, e.Line, "network", fmt.Sprintf("invalid network %q", e.Value))
		}
	}

	// Passo 7: endereçamento interno
	allow4, allow6 := innerProtocolCapabilities(t.Type, t.Params)
	if t.Kind == "mcast" {
		for _, k := range []string{"a_ipv4", "b_ipv4", "a_ipv6", "b_ipv6", "a_llv6", "b_llv6"} {
			for _, e := range doc.Values(k) {
				if strings.TrimSpace(e.Value) != "" && warn != nil {
					warn(filename, e.Line, k, fmt.Sprintf("%s forced empty on mcast tunnel", k))
				}
			}
		}
	} else if t.Type == "direct4" {
		t.AIPv4 = t.ALocal
		t.BIPv4 = t.BLocal
		for _, e := range doc.Values("a_ipv4") {
			if cidr, _, ok := vlinks.ParseCIDR(e.Value, 4); ok {
				t.AIPv4 = cidr
			} else if warn != nil {
				warn(filename, e.Line, "a_ipv4", fmt.Sprintf("invalid CIDR %q", e.Value))
			}
		}
		for _, e := range doc.Values("b_ipv4") {
			if cidr, _, ok := vlinks.ParseCIDR(e.Value, 4); ok {
				t.BIPv4 = cidr
			} else if warn != nil {
				warn(filename, e.Line, "b_ipv4", fmt.Sprintf("invalid CIDR %q", e.Value))
			}
		}
		for _, k := range []string{"a_ipv6", "b_ipv6", "a_llv6", "b_llv6"} {
			for _, e := range doc.Values(k) {
				if strings.TrimSpace(e.Value) != "" && warn != nil {
					warn(filename, e.Line, k, fmt.Sprintf("%s forced empty on direct4", k))
				}
			}
		}
	} else if t.Type == "direct6" {
		t.AIPv6 = t.ALocal
		t.BIPv6 = t.BLocal
		for _, e := range doc.Values("a_ipv6") {
			if cidr, _, ok := vlinks.ParseCIDR(e.Value, 6); ok {
				t.AIPv6 = cidr
			} else if warn != nil {
				warn(filename, e.Line, "a_ipv6", fmt.Sprintf("invalid CIDR %q", e.Value))
			}
		}
		for _, e := range doc.Values("b_ipv6") {
			if cidr, _, ok := vlinks.ParseCIDR(e.Value, 6); ok {
				t.BIPv6 = cidr
			} else if warn != nil {
				warn(filename, e.Line, "b_ipv6", fmt.Sprintf("invalid CIDR %q", e.Value))
			}
		}
		for _, e := range doc.Values("a_llv6") {
			if cidr, ok := parseLinkLocalCIDR6(e.Value); ok {
				t.ALLv6 = cidr
			} else if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "a_llv6", fmt.Sprintf("invalid link-local CIDR %q", e.Value))
			}
		}
		for _, e := range doc.Values("b_llv6") {
			if cidr, ok := parseLinkLocalCIDR6(e.Value); ok {
				t.BLLv6 = cidr
			} else if strings.TrimSpace(e.Value) != "" && warn != nil {
				warn(filename, e.Line, "b_llv6", fmt.Sprintf("invalid link-local CIDR %q", e.Value))
			}
		}
		for _, k := range []string{"a_ipv4", "b_ipv4"} {
			for _, e := range doc.Values(k) {
				if strings.TrimSpace(e.Value) != "" && warn != nil {
					warn(filename, e.Line, k, fmt.Sprintf("%s forced empty on direct6", k))
				}
			}
		}
	} else {
		a4, b4, a6, b6, all6, bll6 := ComputeTunnelIPAM(t.TunnelID)
		if allow4 {
			t.AIPv4 = a4
			t.BIPv4 = b4
			for _, e := range doc.Values("a_ipv4") {
				if strings.TrimSpace(e.Value) == "" {
					t.AIPv4 = ""
				} else if cidr, _, ok := vlinks.ParseCIDR(e.Value, 4); ok {
					t.AIPv4 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "a_ipv4", fmt.Sprintf("invalid CIDR %q", e.Value))
				}
			}
			for _, e := range doc.Values("b_ipv4") {
				if strings.TrimSpace(e.Value) == "" {
					t.BIPv4 = ""
				} else if cidr, _, ok := vlinks.ParseCIDR(e.Value, 4); ok {
					t.BIPv4 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "b_ipv4", fmt.Sprintf("invalid CIDR %q", e.Value))
				}
			}
		} else {
			for _, k := range []string{"a_ipv4", "b_ipv4"} {
				for _, e := range doc.Values(k) {
					if strings.TrimSpace(e.Value) != "" && warn != nil {
						warn(filename, e.Line, k, fmt.Sprintf("%s not supported on %s", k, t.Type))
					}
				}
			}
		}
		if allow6 {
			t.AIPv6 = a6
			t.BIPv6 = b6
			t.ALLv6 = all6
			t.BLLv6 = bll6
			for _, e := range doc.Values("a_ipv6") {
				if strings.TrimSpace(e.Value) == "" {
					t.AIPv6 = ""
				} else if cidr, _, ok := vlinks.ParseCIDR(e.Value, 6); ok {
					t.AIPv6 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "a_ipv6", fmt.Sprintf("invalid CIDR %q", e.Value))
				}
			}
			for _, e := range doc.Values("b_ipv6") {
				if strings.TrimSpace(e.Value) == "" {
					t.BIPv6 = ""
				} else if cidr, _, ok := vlinks.ParseCIDR(e.Value, 6); ok {
					t.BIPv6 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "b_ipv6", fmt.Sprintf("invalid CIDR %q", e.Value))
				}
			}
			for _, e := range doc.Values("a_llv6") {
				if strings.TrimSpace(e.Value) == "" {
					t.ALLv6 = ""
				} else if cidr, ok := parseLinkLocalCIDR6(e.Value); ok {
					t.ALLv6 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "a_llv6", fmt.Sprintf("invalid link-local CIDR %q", e.Value))
				}
			}
			for _, e := range doc.Values("b_llv6") {
				if strings.TrimSpace(e.Value) == "" {
					t.BLLv6 = ""
				} else if cidr, ok := parseLinkLocalCIDR6(e.Value); ok {
					t.BLLv6 = cidr
				} else if warn != nil {
					warn(filename, e.Line, "b_llv6", fmt.Sprintf("invalid link-local CIDR %q", e.Value))
				}
			}
		} else {
			for _, k := range []string{"a_ipv6", "b_ipv6", "a_llv6", "b_llv6"} {
				for _, e := range doc.Values(k) {
					if strings.TrimSpace(e.Value) != "" && warn != nil {
						warn(filename, e.Line, k, fmt.Sprintf("%s not supported on %s", k, t.Type))
					}
				}
			}
		}
	}

	// Flags de roteamento dinâmico (ospfv2, ospfv3, bgp — seção 6.2 e passo 7 da seção 7)
	ospfv2, declV2True, lineV2 := true, false, 0
	for _, e := range doc.Values("ospfv2") {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			ospfv2 = b
			declV2True = b
			lineV2 = e.Line
		} else if warn != nil {
			warn(filename, e.Line, "ospfv2", fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}
	ospfv3, declV3True, lineV3 := true, false, 0
	for _, e := range doc.Values("ospfv3") {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			ospfv3 = b
			declV3True = b
			lineV3 = e.Line
		} else if warn != nil {
			warn(filename, e.Line, "ospfv3", fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}
	bgp, declBGPTrue, lineBGP := false, false, 0
	for _, e := range doc.Values("bgp") {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			bgp = b
			declBGPTrue = b
			lineBGP = e.Line
		} else if warn != nil {
			warn(filename, e.Line, "bgp", fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}

	hasInnerV4 := t.AIPv4 != "" && t.BIPv4 != ""
	hasInnerV6 := (t.AIPv6 != "" && t.BIPv6 != "") || (t.ALLv6 != "" && t.BLLv6 != "")
	if t.Kind == "mcast" {
		if declV2True && warn != nil {
			warn(filename, lineV2, "ospfv2", "ospfv2 forced to false on mcast tunnel")
		}
		if declV3True && warn != nil {
			warn(filename, lineV3, "ospfv3", "ospfv3 forced to false on mcast tunnel")
		}
		if declBGPTrue && warn != nil {
			warn(filename, lineBGP, "bgp", "bgp forced to false on mcast tunnel")
		}
		ospfv2, ospfv3, bgp = false, false, false
	} else {
		if !hasInnerV4 {
			if declV2True && warn != nil {
				warn(filename, lineV2, "ospfv2", "ospfv2 forced to false because tunnel lacks inner IPv4 addressing")
			}
			ospfv2 = false
		}
		if !hasInnerV6 {
			if declV3True && warn != nil {
				warn(filename, lineV3, "ospfv3", "ospfv3 forced to false because tunnel lacks inner IPv6 addressing")
			}
			ospfv3 = false
		}
		if !hasInnerV4 && !hasInnerV6 {
			if declBGPTrue && warn != nil {
				warn(filename, lineBGP, "bgp", "bgp forced to false because tunnel lacks inner IP addressing")
			}
			bgp = false
		}
	}
	t.OSPFv2 = ospfv2
	t.OSPFv3 = ospfv3
	t.BGP = bgp

	// Passo 8: path_mtu, overhead, mtu, ttl, keepalive
	if t.Kind == "p2p" {
		if t.AMTU < t.BMTU {
			t.PathMTU = t.AMTU
		} else {
			t.PathMTU = t.BMTU
		}
	} else {
		minPath := 576
		if t.Family == 6 {
			minPath = 1280
		}
		t.PathMTU = 1500
		for _, e := range doc.Values("path_mtu") {
			n, convErr := strconv.Atoi(strings.TrimSpace(e.Value))
			if convErr == nil && n >= minPath && n <= 9216 {
				t.PathMTU = n
			} else if warn != nil {
				warn(filename, e.Line, "path_mtu", fmt.Sprintf("invalid path_mtu %q", e.Value))
			}
		}
	}

	t.Overhead = CalculateOverhead(t.Type, t.Params)
	mtuMax := t.PathMTU - t.Overhead
	if mtuMax > 9216 {
		mtuMax = 9216
	}
	mtuMin := 576
	if t.AIPv6 != "" || t.ALLv6 != "" || t.BIPv6 != "" || t.BLLv6 != "" || t.Type == "direct6" || t.Kind == "mcast" {
		mtuMin = 1280
	}

	if mtuMax < mtuMin {
		if mtuMax < 0 {
			t.MTU = 0
		} else {
			t.MTU = mtuMax
		}
		if warn != nil {
			warn(filename, 0, "mtu", fmt.Sprintf("degenerate MTU: path_mtu(%d)-overhead(%d)=%d < mtu_min(%d)", t.PathMTU, t.Overhead, mtuMax, mtuMin))
		}
	} else {
		t.MTU = mtuMax
		for _, e := range doc.Values("mtu") {
			n, convErr := strconv.Atoi(strings.TrimSpace(e.Value))
			if convErr != nil {
				if warn != nil {
					warn(filename, e.Line, "mtu", fmt.Sprintf("invalid mtu %q", e.Value))
				}
				continue
			}
			if n == 0 {
				t.MTU = mtuMax
			} else if n >= mtuMin && n <= mtuMax {
				t.MTU = n
			} else {
				t.MTU = mtuMax
				if warn != nil {
					warn(filename, e.Line, "mtu", fmt.Sprintf("mtu %d out of [%d, %d]; clamping to %d", n, mtuMin, mtuMax, mtuMax))
				}
			}
		}
	}

	// TTL
	defTTL := 64
	switch {
	case t.Kind == "mcast":
		defTTL = 64
		if mg := asString(t.Params["mcast_group"]); mg != "" {
			if addr, aErr := netip.ParseAddr(mg); aErr == nil && addr.IsLinkLocalMulticast() {
				defTTL = 1
			} else if aErr == nil && addr.Is6() {
				b := addr.As16()
				// ff02::/16, ff12::/16, ff32::/16 (escopo 2 = link-local)
				if b[0] == 0xff && (b[1]&0x0f) == 0x02 {
					defTTL = 1
				}
			}
		}
	case t.Type == "direct4" || t.Type == "direct6" || t.Type == "macsec" ||
		strings.HasPrefix(t.Type, "wireguard") || strings.HasPrefix(t.Type, "esp") ||
		strings.HasPrefix(t.Type, "ipsec-natt") || strings.HasPrefix(t.Type, "openvpn-"):
		defTTL = 0
	}
	t.TTL = defTTL
	for _, e := range doc.Values("ttl") {
		n, convErr := strconv.Atoi(strings.TrimSpace(e.Value))
		if convErr == nil && n >= 0 && n <= 255 {
			t.TTL = n
		} else if warn != nil {
			warn(filename, e.Line, "ttl", fmt.Sprintf("invalid ttl %q", e.Value))
		}
	}

	// Keepalive
	supportsKeepalive := strings.HasPrefix(t.Type, "wireguard") ||
		strings.HasPrefix(t.Type, "openvpn-") ||
		strings.HasPrefix(t.Type, "ipsec-natt") ||
		strings.HasPrefix(t.Type, "l2tp") ||
		t.Type == "gre4"

	hasNAT := t.AVLinkType == "nat4" || t.AVLinkType == "nat6" || t.BVLinkType == "nat4" || t.BVLinkType == "nat6"
	hasDNATOrAsym := t.AVLinkType == "dnat4" || t.AVLinkType == "dnat6" || t.BVLinkType == "dnat4" || t.BVLinkType == "dnat6" ||
		(t.Kind == "p2p" && (t.ADirection != "both" || t.BDirection != "both"))

	defKA := 0
	if hasNAT {
		defKA = 15
	} else if supportsKeepalive && hasDNATOrAsym {
		defKA = 15
	}
	t.Keepalive = defKA
	for _, e := range doc.Values("keepalive") {
		n, convErr := strconv.Atoi(strings.TrimSpace(e.Value))
		if convErr != nil || n < 0 || n > 3600 {
			if warn != nil {
				warn(filename, e.Line, "keepalive", fmt.Sprintf("invalid keepalive %q", e.Value))
			}
			continue
		}
		if hasNAT && n == 0 {
			if warn != nil {
				warn(filename, e.Line, "keepalive", "keepalive=0 not allowed with nat4/nat6; imposing 15")
			}
			t.Keepalive = 15
		} else {
			t.Keepalive = n
		}
	}

	return t, nil
}

// LoadTunnelsDir carrega /etc/railapp/tunnels/*.ini em ordem lexicográfica e verifica permissões (0700/0600).
func LoadTunnelsDir(dir string, persistUUID bool, warn ini.WarnFunc) (map[string]Tunnel, error) {
	if dir == "" {
		dir = DefaultTunnelsDir
	}
	out := make(map[string]Tunnel)
	if st, err := os.Stat(dir); err == nil {
		if st.Mode().Perm()&0o077 != 0 && warn != nil {
			warn(dir, 0, "permissions", fmt.Sprintf("SECURITY WARNING: tunnel directory %s has insecure permissions %04o (expected 0700)", dir, st.Mode().Perm()))
		}
	}
	files, err := ini.ListINIFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		if st, sErr := os.Stat(path); sErr == nil && st.Mode().Perm()&0o077 != 0 && warn != nil {
			warn(path, 0, "permissions", fmt.Sprintf("SECURITY WARNING: tunnel file %s has insecure permissions %04o (expected 0600)", path, st.Mode().Perm()))
		}
		base := strings.TrimSuffix(filepath.Base(path), ".ini")
		if _, _, _, _, _, _, nErr := ParseTunnelName(base); nErr != nil {
			if warn != nil {
				warn(path, 0, "name", nErr.Error())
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
		tun, pErr := ParseTunnel(path, base, data, persistUUID, warn)
		if pErr != nil {
			if warn != nil {
				warn(path, 0, "name", pErr.Error())
			}
			continue
		}
		out[base] = tun
	}
	return out, nil
}

// FormatINI serializa um Tunnel para o formato .ini plano simétrico.
func FormatINI(t Tunnel) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "uuid=%s\n", t.UUID)
	fmt.Fprintf(&b, "status=%s\n", t.Status)
	if t.Network != "" {
		fmt.Fprintf(&b, "network=%s\n", t.Network)
	}
	if t.Description != "" {
		fmt.Fprintf(&b, "description=%s\n", t.Description)
	}
	if t.Kind == "p2p" && t.Type != "direct4" && t.Type != "direct6" {
		fmt.Fprintf(&b, "tunnel_id=%d\n", t.TunnelID)
	}
	if t.Kind == "mcast" {
		if t.TrustedPath {
			b.WriteString("trusted_path=true\n")
		} else {
			b.WriteString("trusted_path=false\n")
		}
		fmt.Fprintf(&b, "path_mtu=%d\n", t.PathMTU)
	}
	fmt.Fprintf(&b, "mtu=%d\n", t.MTU)
	fmt.Fprintf(&b, "ttl=%d\n", t.TTL)
	fmt.Fprintf(&b, "df=%s\n", t.DF)
	fmt.Fprintf(&b, "keepalive=%d\n", t.Keepalive)
	fmt.Fprintf(&b, "ospfv2=%t\n", t.OSPFv2)
	fmt.Fprintf(&b, "ospfv3=%t\n", t.OSPFv3)
	fmt.Fprintf(&b, "bgp=%t\n", t.BGP)

	if t.Kind == "p2p" {
		fmt.Fprintf(&b, "a_crid=%s\n", t.ACRID)
		fmt.Fprintf(&b, "a_vlink=%s\n", t.AVLink)
		fmt.Fprintf(&b, "a_vlink_uuid=%s\n", t.AVLinkUUID)
		fmt.Fprintf(&b, "a_vlink_type=%s\n", t.AVLinkType)
		fmt.Fprintf(&b, "a_direction=%s\n", t.ADirection)
		fmt.Fprintf(&b, "a_trusted=%t\n", t.ATrusted)
		fmt.Fprintf(&b, "a_group=%s\n", t.AGroup)
		fmt.Fprintf(&b, "a_interface=%s\n", t.AInterface)
		fmt.Fprintf(&b, "a_mtu=%d\n", t.AMTU)
		fmt.Fprintf(&b, "a_bw_up=%d\n", t.ABWUp)
		fmt.Fprintf(&b, "a_bw_down=%d\n", t.ABWDown)
		fmt.Fprintf(&b, "a_local=%s\n", t.ALocal)
		if t.AGateway != "" {
			fmt.Fprintf(&b, "a_gateway=%s\n", t.AGateway)
		}
		if t.ABind != "" {
			fmt.Fprintf(&b, "a_bind=%s\n", t.ABind)
		}
		if t.AEndpoint != "" {
			fmt.Fprintf(&b, "a_endpoint=%s\n", t.AEndpoint)
		}
		if t.APort > 0 {
			fmt.Fprintf(&b, "a_port=%d\n", t.APort)
		}
		if t.AIPv4 != "" {
			fmt.Fprintf(&b, "a_ipv4=%s\n", t.AIPv4)
		}
		if t.AIPv6 != "" {
			fmt.Fprintf(&b, "a_ipv6=%s\n", t.AIPv6)
		}
		if t.ALLv6 != "" {
			fmt.Fprintf(&b, "a_llv6=%s\n", t.ALLv6)
		}

		fmt.Fprintf(&b, "b_crid=%s\n", t.BCRID)
		fmt.Fprintf(&b, "b_vlink=%s\n", t.BVLink)
		fmt.Fprintf(&b, "b_vlink_uuid=%s\n", t.BVLinkUUID)
		fmt.Fprintf(&b, "b_vlink_type=%s\n", t.BVLinkType)
		fmt.Fprintf(&b, "b_direction=%s\n", t.BDirection)
		fmt.Fprintf(&b, "b_trusted=%t\n", t.BTrusted)
		fmt.Fprintf(&b, "b_group=%s\n", t.BGroup)
		fmt.Fprintf(&b, "b_interface=%s\n", t.BInterface)
		fmt.Fprintf(&b, "b_mtu=%d\n", t.BMTU)
		fmt.Fprintf(&b, "b_bw_up=%d\n", t.BBWUp)
		fmt.Fprintf(&b, "b_bw_down=%d\n", t.BBWDown)
		fmt.Fprintf(&b, "b_local=%s\n", t.BLocal)
		if t.BGateway != "" {
			fmt.Fprintf(&b, "b_gateway=%s\n", t.BGateway)
		}
		if t.BBind != "" {
			fmt.Fprintf(&b, "b_bind=%s\n", t.BBind)
		}
		if t.BEndpoint != "" {
			fmt.Fprintf(&b, "b_endpoint=%s\n", t.BEndpoint)
		}
		if t.BPort > 0 {
			fmt.Fprintf(&b, "b_port=%d\n", t.BPort)
		}
		if t.BIPv4 != "" {
			fmt.Fprintf(&b, "b_ipv4=%s\n", t.BIPv4)
		}
		if t.BIPv6 != "" {
			fmt.Fprintf(&b, "b_ipv6=%s\n", t.BIPv6)
		}
		if t.BLLv6 != "" {
			fmt.Fprintf(&b, "b_llv6=%s\n", t.BLLv6)
		}
	}

	var pKeys []string
	for k := range t.Params {
		pKeys = append(pKeys, k)
	}
	sort.Strings(pKeys)
	for _, k := range pKeys {
		val := t.Params[k]
		switch x := val.(type) {
		case string:
			if x != "" {
				fmt.Fprintf(&b, "%s=%s\n", k, x)
			}
		case bool:
			fmt.Fprintf(&b, "%s=%t\n", k, x)
		default:
			fmt.Fprintf(&b, "%s=%v\n", k, x)
		}
	}
	return []byte(b.String())
}

// WriteTunnelINI grava atomicamente /etc/railapp/tunnels/<name>.ini com permissão 0600 (dir 0700).
func WriteTunnelINI(dir string, t Tunnel) error {
	if dir == "" {
		dir = DefaultTunnelsDir
	}
	if _, _, _, _, _, _, err := ParseTunnelName(t.Name); err != nil {
		return err
	}
	return ini.WriteFileAtomic(filepath.Join(dir, t.Name+".ini"), 0o700, 0o600, FormatINI(t))
}
