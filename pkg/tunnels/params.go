package tunnels

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/curve25519"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/servers"
)

var (
	reWGKeyB64   = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
	reHexLower   = regexp.MustCompile(`^[0-9a-f]+$`)
	reSPIHex     = regexp.MustCompile(`^0x[0-9a-f]{1,8}$`)
	reIPSecKeyHx = regexp.MustCompile(`^0x[0-9a-f]+$`)
	reMAC        = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
	reBridgeName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,15}$`)
	reMemberTok  = regexp.MustCompile(`^(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2})[a-z]$`)
)

// DeriveWireGuardPublicKey deriva a chave pública Base64 a partir da chave privada Base64 de 32 bytes.
func DeriveWireGuardPublicKey(privB64 string) (string, bool) {
	if !reWGKeyB64.MatchString(privB64) {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(privB64)
	if err != nil || len(raw) != 32 {
		return "", false
	}
	pub, err := curve25519.X25519(raw, curve25519.Basepoint)
	if err != nil || len(pub) != 32 {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(pub), true
}

// GenerateWireGuardKeyPair gera um par de chaves Curve25519 (clamped) via crypto/rand.
func GenerateWireGuardKeyPair() (privB64, pubB64 string, err error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return "", "", err
	}
	priv[0] &= 248
	priv[31] = (priv[31] & 127) | 64
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(priv[:]), base64.StdEncoding.EncodeToString(pub), nil
}

// GenerateWireGuardPSK gera uma chave pré-compartilhada de 32 bytes via crypto/rand.
func GenerateWireGuardPSK() (string, error) {
	var psk [32]byte
	if _, err := rand.Read(psk[:]); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(psk[:]), nil
}

func validWGKey32(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if !reWGKeyB64.MatchString(t) {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(t)
	if err != nil || len(raw) != 32 {
		return "", false
	}
	return t, true
}

func validBase64Blob(s string) (string, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return "", true
	}
	raw, err := base64.StdEncoding.DecodeString(t)
	if err != nil || len(raw) == 0 {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(raw), true
}

func parseEncapLimit(doc *ini.Document, family int, warn ini.WarnFunc) int {
	if family != 6 {
		for _, e := range doc.Values("encaplimit") {
			if strings.TrimSpace(e.Value) != "0" && warn != nil {
				warn(doc.File, e.Line, "encaplimit", "encaplimit fixed to 0 on IPv4 tunnel")
			}
		}
		return 0
	}
	res := 4
	for _, e := range doc.Values("encaplimit") {
		s := strings.ToLower(strings.TrimSpace(e.Value))
		if s == "none" || s == "-1" {
			res = -1
			continue
		}
		n, err := strconv.Atoi(s)
		if err == nil && n >= -1 && n <= 255 {
			res = n
		} else if warn != nil {
			warn(doc.File, e.Line, "encaplimit", fmt.Sprintf("invalid encaplimit %q", e.Value))
		}
	}
	return res
}

func parseUint32Param(doc *ini.Document, key string, minVal, maxVal uint64, def uint64, warn ini.WarnFunc) uint64 {
	res := def
	for _, e := range doc.Values(key) {
		v, err := strconv.ParseUint(strings.TrimSpace(e.Value), 10, 64)
		if err == nil && v >= minVal && v <= maxVal {
			res = v
		} else if warn != nil {
			warn(doc.File, e.Line, key, fmt.Sprintf("invalid %s %q", key, e.Value))
		}
	}
	return res
}

func parseBoolParam(doc *ini.Document, key string, def bool, warn ini.WarnFunc) bool {
	res := def
	for _, e := range doc.Values(key) {
		if b, ok := ini.ParseBoolINI(e.Value); ok {
			res = b
		} else if warn != nil {
			warn(doc.File, e.Line, key, fmt.Sprintf("invalid boolean %q", e.Value))
		}
	}
	return res
}

// resolveParams resolve o objeto params (Categorias A..N da seção 6.5) e retorna params + layer ajustado.
func resolveParams(doc *ini.Document, ttype string, family int, tunnelID int, mcastVNI int, warn ini.WarnFunc) (map[string]any, string) {
	params := make(map[string]any)
	spec := typeByName[ttype]
	layer := spec.Layer

	switch ttype {
	case "direct4", "direct6", "ipip4":
		// Categoria A: params vazio {}
		return params, layer

	case "sit4", "ip6tnl":
		// Categoria B
		mode := "any"
		for _, e := range doc.Values("mode") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "any" || (ttype == "sit4" && cand == "ipip") || (ttype == "ip6tnl" && (cand == "ipip6" || cand == "ip6ip6")) {
				mode = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "mode", fmt.Sprintf("invalid mode %q for %s", e.Value, ttype))
			}
		}
		encap := 0
		if ttype == "ip6tnl" {
			encap = parseEncapLimit(doc, 6, warn)
		} else {
			_ = parseEncapLimit(doc, 4, warn)
		}
		params["mode"] = mode
		params["encaplimit"] = encap

	case "gre4", "gre6", "gretap4", "gretap6":
		// Categoria C
		defKey := uint64(0)
		if tunnelID > 0 {
			defKey = uint64(tunnelID)
		}
		params["gre_key"] = parseUint32Param(doc, "gre_key", 0, 4294967295, defKey, warn)
		params["gre_csum"] = parseBoolParam(doc, "gre_csum", false, warn)
		params["gre_seq"] = parseBoolParam(doc, "gre_seq", false, warn)
		params["encaplimit"] = parseEncapLimit(doc, family, warn)

	case "erspan4", "erspan6":
		// Categoria D
		defKey := uint64(1)
		if tunnelID > 0 {
			defKey = uint64(tunnelID)
		}
		greKey := parseUint32Param(doc, "gre_key", 1, 4294967295, defKey, warn)
		ver := int(parseUint32Param(doc, "erspan_ver", 1, 2, 1, warn))
		idx := int(parseUint32Param(doc, "erspan_idx", 0, 1048575, 0, warn))
		dir := "ingress"
		for _, e := range doc.Values("erspan_dir") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "ingress" || cand == "egress" {
				dir = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "erspan_dir", fmt.Sprintf("invalid erspan_dir %q", e.Value))
			}
		}
		hwid := int(parseUint32Param(doc, "erspan_hwid", 0, 63, 0, warn))
		params["gre_key"] = greKey
		params["erspan_ver"] = ver
		params["erspan_idx"] = idx
		params["erspan_dir"] = dir
		params["erspan_hwid"] = hwid
		params["encaplimit"] = parseEncapLimit(doc, family, warn)

	case "eoip4", "eoip6":
		// Categoria E
		defID := uint64(0)
		if tunnelID > 0 && tunnelID <= 65535 {
			defID = uint64(tunnelID)
		}
		params["eoip_id"] = int(parseUint32Param(doc, "eoip_id", 0, 65535, defID, warn))
		params["encaplimit"] = parseEncapLimit(doc, family, warn)

	case "vxlan4", "vxlan6", "geneve4", "geneve6":
		// Categoria F
		defVNI := uint64(0)
		if tunnelID > 0 {
			defVNI = uint64(tunnelID)
		}
		vni := int(parseUint32Param(doc, "vni", 1, 16777215, defVNI, warn))
		isGeneve := strings.HasPrefix(ttype, "geneve")
		learning := true
		if isGeneve {
			learning = false
			for _, e := range doc.Values("learning") {
				if b, ok := ini.ParseBoolINI(e.Value); !ok || b {
					if warn != nil {
						warn(doc.File, e.Line, "learning", "learning fixed to false on geneve")
					}
				}
			}
		} else {
			learning = parseBoolParam(doc, "learning", true, warn)
		}
		defCSum := family == 6
		udpCSum := parseBoolParam(doc, "udp_csum", defCSum, warn)
		optsLen := 0
		if isGeneve {
			for _, e := range doc.Values("geneve_opts_len") {
				n, err := strconv.Atoi(strings.TrimSpace(e.Value))
				if err == nil && n >= 0 && n <= 252 && n%4 == 0 {
					optsLen = n
				} else if warn != nil {
					warn(doc.File, e.Line, "geneve_opts_len", fmt.Sprintf("invalid geneve_opts_len %q", e.Value))
				}
			}
		} else {
			for _, e := range doc.Values("geneve_opts_len") {
				if strings.TrimSpace(e.Value) != "0" && warn != nil {
					warn(doc.File, e.Line, "geneve_opts_len", "geneve_opts_len fixed to 0 on vxlan")
				}
			}
		}
		params["vni"] = vni
		params["learning"] = learning
		params["udp_csum"] = udpCSum
		params["geneve_opts_len"] = optsLen

	case "vxlan-mcast4", "vxlan-mcast6":
		// Categoria G
		for _, e := range doc.Values("vni") {
			if n, err := strconv.Atoi(strings.TrimSpace(e.Value)); err != nil || n != mcastVNI {
				if warn != nil {
					warn(doc.File, e.Line, "vni", fmt.Sprintf("vni %q diverges from filename vni %d", e.Value, mcastVNI))
				}
			}
		}
		mcastGrp := ""
		for _, e := range doc.Values("mcast_group") {
			s := strings.TrimSpace(e.Value)
			if s == "" {
				mcastGrp = ""
				continue
			}
			addr, err := netip.ParseAddr(s)
			if err == nil && !addr.Is4In6() && addr.IsMulticast() && ((family == 4 && addr.Is4()) || (family == 6 && addr.Is6())) {
				mcastGrp = addr.String()
			} else if warn != nil {
				warn(doc.File, e.Line, "mcast_group", fmt.Sprintf("invalid multicast group %q", e.Value))
			}
		}
		dstport := int(parseUint32Param(doc, "dstport", 1, 65535, 4789, warn))
		bridge := fmt.Sprintf("br-%d", mcastVNI)
		for _, e := range doc.Values("bridge") {
			cand := strings.TrimSpace(e.Value)
			if reBridgeName.MatchString(cand) {
				bridge = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "bridge", fmt.Sprintf("invalid bridge %q", e.Value))
			}
		}
		learning := parseBoolParam(doc, "learning", true, warn)
		udpCSum := parseBoolParam(doc, "udp_csum", family == 6, warn)
		members := ""
		if rawMem, line, ok := doc.LastRaw("members"); ok && strings.TrimSpace(rawMem) != "" {
			seen := make(map[string]bool)
			var list []string
			for _, tok := range strings.Split(rawMem, ",") {
				m := strings.ToLower(strings.TrimSpace(tok))
				if m == "" {
					continue
				}
				if reMemberTok.MatchString(m) {
					if !seen[m] {
						seen[m] = true
						list = append(list, m)
					}
				} else if warn != nil {
					warn(doc.File, line, "members", fmt.Sprintf("invalid member token %q", tok))
				}
			}
			sort.Strings(list)
			members = strings.Join(list, ",")
		}
		params["vni"] = mcastVNI
		params["mcast_group"] = mcastGrp
		params["dstport"] = dstport
		params["bridge"] = bridge
		params["learning"] = learning
		params["udp_csum"] = udpCSum
		params["members"] = members
		_ = servers.ValidSRVID

	case "fou4", "fou6", "gue4", "gue6":
		// Categoria H
		proto := "gre"
		for _, e := range doc.Values("fou_proto") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			valid := cand == "gre" || cand == "gretap" ||
				(family == 4 && (cand == "ipip" || cand == "sit")) ||
				(family == 6 && cand == "ip6tnl")
			if valid {
				proto = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "fou_proto", fmt.Sprintf("invalid fou_proto %q for %s", e.Value, ttype))
			}
		}
		if proto == "gretap" {
			layer = "l2"
		} else {
			layer = "l3"
		}
		isGRE := proto == "gre" || proto == "gretap"
		var greKey uint64
		var greCSum, greSeq bool
		if isGRE {
			defKey := uint64(0)
			if tunnelID > 0 {
				defKey = uint64(tunnelID)
			}
			greKey = parseUint32Param(doc, "gre_key", 0, 4294967295, defKey, warn)
			greCSum = parseBoolParam(doc, "gre_csum", false, warn)
			greSeq = parseBoolParam(doc, "gre_seq", false, warn)
		} else {
			for _, k := range []string{"gre_key", "gre_csum", "gre_seq"} {
				for _, e := range doc.Values(k) {
					if warn != nil {
						warn(doc.File, e.Line, k, fmt.Sprintf("%s ignored when fou_proto=%s", k, proto))
					}
				}
			}
		}
		autoSport := parseBoolParam(doc, "auto_sport", true, warn)
		encap := parseEncapLimit(doc, family, warn)
		params["fou_proto"] = proto
		params["gre_key"] = greKey
		params["gre_csum"] = greCSum
		params["gre_seq"] = greSeq
		params["auto_sport"] = autoSport
		params["encaplimit"] = encap

	case "bareudp4", "bareudp6":
		// Categoria I
		etype := "ipv4"
		for _, e := range doc.Values("ethertype") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "ipv4" || cand == "ipv6" {
				etype = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "ethertype", fmt.Sprintf("invalid ethertype %q", e.Value))
			}
		}
		defMulti := etype == "ipv4"
		multi := parseBoolParam(doc, "multiprotocol", defMulti, warn)
		params["ethertype"] = etype
		params["multiprotocol"] = multi

	case "l2tp4", "l2tp6":
		// Categoria J
		defID := uint64(0)
		if tunnelID > 0 {
			defID = uint64(tunnelID)
		}
		params["a_l2tp_tid"] = parseUint32Param(doc, "a_l2tp_tid", 1, 4294967295, defID, warn)
		params["b_l2tp_tid"] = parseUint32Param(doc, "b_l2tp_tid", 1, 4294967295, defID, warn)
		params["a_l2tp_sid"] = parseUint32Param(doc, "a_l2tp_sid", 1, 4294967295, defID, warn)
		params["b_l2tp_sid"] = parseUint32Param(doc, "b_l2tp_sid", 1, 4294967295, defID, warn)
		for _, ck := range []string{"a_l2tp_cookie", "b_l2tp_cookie"} {
			val := ""
			for _, e := range doc.Values(ck) {
				s := strings.ToLower(strings.TrimSpace(e.Value))
				if s == "" || ((len(s) == 8 || len(s) == 16) && reHexLower.MatchString(s)) {
					val = s
				} else if warn != nil {
					warn(doc.File, e.Line, ck, fmt.Sprintf("invalid l2tp cookie %q", e.Value))
				}
			}
			params[ck] = val
		}

	case "wireguard4", "wireguard6":
		// Categoria K
		for _, k := range []string{"a_privkey", "a_pubkey", "b_privkey", "b_pubkey", "psk"} {
			val := ""
			for _, e := range doc.Values(k) {
				s := strings.TrimSpace(e.Value)
				if s == "" {
					val = ""
				} else if valid, ok := validWGKey32(s); ok {
					val = valid
				} else if warn != nil {
					warn(doc.File, e.Line, k, fmt.Sprintf("invalid WireGuard Base64 key in %s", k))
				}
			}
			params[k] = val
		}

	case "esp4", "esp6", "ipsec-natt4", "ipsec-natt6":
		// Categoria L
		isNATT := strings.HasPrefix(ttype, "ipsec-natt")
		cipher := "aes-256-gcm"
		for _, e := range doc.Values("ipsec_cipher") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			switch cand {
			case "aes-256-gcm", "aes-128-gcm", "chacha20-poly1305", "aes-256-cbc-sha256":
				cipher = cand
			default:
				if warn != nil {
					warn(doc.File, e.Line, "ipsec_cipher", fmt.Sprintf("invalid ipsec_cipher %q", e.Value))
				}
			}
		}
		aSPI, bSPI := "", ""
		for _, sp := range []struct {
			k   string
			dst *string
		}{{"a_spi", &aSPI}, {"b_spi", &bSPI}} {
			for _, e := range doc.Values(sp.k) {
				s := strings.ToLower(strings.TrimSpace(e.Value))
				if s == "" {
					*sp.dst = ""
				} else if reSPIHex.MatchString(s) && strings.TrimLeft(s[2:], "0") != "" {
					*sp.dst = s
				} else if warn != nil {
					warn(doc.File, e.Line, sp.k, fmt.Sprintf("invalid SPI %q", e.Value))
				}
			}
		}

		mode := "ikev2"
		if !isNATT && aSPI != "" {
			mode = "static"
		}
		for _, e := range doc.Values("ipsec_mode") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "ikev2" {
				mode = "ikev2"
			} else if cand == "static" {
				if isNATT {
					if warn != nil {
						warn(doc.File, e.Line, "ipsec_mode", "static mode not supported on ipsec-natt; forcing ikev2")
					}
					mode = "ikev2"
				} else {
					mode = "static"
				}
			} else if warn != nil {
				warn(doc.File, e.Line, "ipsec_mode", fmt.Sprintf("invalid ipsec_mode %q", e.Value))
			}
		}

		defXFRM := uint64(0)
		if tunnelID > 0 {
			defXFRM = uint64(tunnelID)
		}
		xfrmID := parseUint32Param(doc, "xfrm_if_id", 1, 4294967295, defXFRM, warn)

		psk := ""
		for _, e := range doc.Values("psk") {
			if len(e.Value) <= 255 && !ini.HasControlChars(e.Value) {
				psk = e.Value
			} else if warn != nil {
				warn(doc.File, e.Line, "psk", "invalid ipsec psk")
			}
		}

		expectedHexLen := 72
		switch cipher {
		case "aes-128-gcm":
			expectedHexLen = 40
		case "aes-256-cbc-sha256":
			expectedHexLen = 128
		}
		aKey, bKey := "", ""
		for _, kp := range []struct {
			k   string
			dst *string
		}{{"a_ipsec_key", &aKey}, {"b_ipsec_key", &bKey}} {
			for _, e := range doc.Values(kp.k) {
				s := strings.ToLower(strings.TrimSpace(e.Value))
				if s == "" {
					*kp.dst = ""
				} else if reIPSecKeyHx.MatchString(s) && len(s)-2 == expectedHexLen {
					*kp.dst = s
				} else if warn != nil {
					warn(doc.File, e.Line, kp.k, fmt.Sprintf("invalid %s length/format for %s", kp.k, cipher))
				}
			}
		}

		params["ipsec_mode"] = mode
		params["ipsec_cipher"] = cipher
		params["xfrm_if_id"] = xfrmID
		params["psk"] = psk
		params["a_spi"] = aSPI
		params["b_spi"] = bSPI
		params["a_ipsec_key"] = aKey
		params["b_ipsec_key"] = bKey

	case "openvpn-udp4", "openvpn-udp6", "openvpn-tcp4", "openvpn-tcp6":
		// Categoria M
		cipher := "AES-256-GCM"
		for _, e := range doc.Values("ovpn_cipher") {
			cand := strings.ToUpper(strings.TrimSpace(e.Value))
			switch cand {
			case "AES-256-GCM", "AES-128-GCM", "CHACHA20-POLY1305":
				cipher = cand
			default:
				if warn != nil {
					warn(doc.File, e.Line, "ovpn_cipher", fmt.Sprintf("invalid ovpn_cipher %q", e.Value))
				}
			}
		}
		role := "auto"
		for _, e := range doc.Values("ovpn_role") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "auto" || cand == "a-server" || cand == "b-server" {
				role = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "ovpn_role", fmt.Sprintf("invalid ovpn_role %q", e.Value))
			}
		}
		params["ovpn_cipher"] = cipher
		params["ovpn_role"] = role
		for _, bk := range []string{"ca_cert", "a_cert", "b_cert", "a_privkey", "b_privkey", "tls_crypt_key"} {
			val := ""
			for _, e := range doc.Values(bk) {
				if b64, ok := validBase64Blob(e.Value); ok {
					val = b64
				} else if warn != nil {
					warn(doc.File, e.Line, bk, fmt.Sprintf("invalid base64 in %s", bk))
				}
			}
			params[bk] = val
		}

	case "macsec":
		// Categoria N
		mode := "static"
		for _, e := range doc.Values("macsec_mode") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			if cand == "static" || cand == "mka" {
				mode = cand
			} else if warn != nil {
				warn(doc.File, e.Line, "macsec_mode", fmt.Sprintf("invalid macsec_mode %q", e.Value))
			}
		}
		cipher := "gcm-aes-128"
		for _, e := range doc.Values("macsec_cipher") {
			cand := strings.ToLower(strings.TrimSpace(e.Value))
			switch cand {
			case "gcm-aes-128", "gcm-aes-256", "gcm-aes-xpn-128", "gcm-aes-xpn-256":
				cipher = cand
			default:
				if warn != nil {
					warn(doc.File, e.Line, "macsec_cipher", fmt.Sprintf("invalid macsec_cipher %q", e.Value))
				}
			}
		}
		mport := int(parseUint32Param(doc, "macsec_port", 1, 65535, 1, warn))
		sendSCI := parseBoolParam(doc, "send_sci", true, warn)
		sakLen := 32
		if strings.HasSuffix(cipher, "256") {
			sakLen = 64
		}
		params["macsec_mode"] = mode
		params["macsec_cipher"] = cipher
		params["macsec_port"] = mport
		params["send_sci"] = sendSCI
		for _, mk := range []string{"a_mac", "b_mac"} {
			val := ""
			for _, e := range doc.Values(mk) {
				s := strings.ToLower(strings.TrimSpace(e.Value))
				if s == "" || reMAC.MatchString(s) {
					val = s
				} else if warn != nil {
					warn(doc.File, e.Line, mk, fmt.Sprintf("invalid MAC %q", e.Value))
				}
			}
			params[mk] = val
		}
		for _, sk := range []string{"a_sak", "b_sak"} {
			val := ""
			for _, e := range doc.Values(sk) {
				s := strings.ToLower(strings.TrimSpace(e.Value))
				if s == "" || (len(s) == sakLen && reHexLower.MatchString(s)) {
					val = s
				} else if warn != nil {
					warn(doc.File, e.Line, sk, fmt.Sprintf("invalid SAK %q for %s", e.Value, cipher))
				}
			}
			params[sk] = val
		}
		ckn := ""
		for _, e := range doc.Values("macsec_ckn") {
			s := strings.ToLower(strings.TrimSpace(e.Value))
			if s == "" || (len(s) >= 2 && len(s) <= 64 && len(s)%2 == 0 && reHexLower.MatchString(s)) {
				ckn = s
			} else if warn != nil {
				warn(doc.File, e.Line, "macsec_ckn", fmt.Sprintf("invalid CKN %q", e.Value))
			}
		}
		cak := ""
		for _, e := range doc.Values("macsec_cak") {
			s := strings.ToLower(strings.TrimSpace(e.Value))
			if s == "" || ((len(s) == 32 || len(s) == 64) && reHexLower.MatchString(s)) {
				cak = s
			} else if warn != nil {
				warn(doc.File, e.Line, "macsec_cak", fmt.Sprintf("invalid CAK %q", e.Value))
			}
		}
		params["macsec_ckn"] = ckn
		params["macsec_cak"] = cak
	}

	return params, layer
}

func asInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case uint64:
		return int(x)
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return 0
}

func asUint64(v any) uint64 {
	switch x := v.(type) {
	case uint64:
		return x
	case int:
		if x > 0 {
			return uint64(x)
		}
	case int64:
		if x > 0 {
			return uint64(x)
		}
	case float64:
		if x > 0 {
			return uint64(x)
		}
	}
	return 0
}

func asBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
