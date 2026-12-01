package servers

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/patrickbrandao/railapp/pkg/ini"
)

const (
	DefaultServerINIPath = "/etc/railapp/server.ini"
	DefaultServersDir    = "/etc/railapp/servers"
	DefaultMachineIDPath = "/etc/machine-id"
	DefaultKVSyncPort    = 48100
)

var (
	reSRVID     = regexp.MustCompile(`^(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2})$`)
	reSlug      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	reDNSLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reAllDigits = regexp.MustCompile(`^[0-9]+$`)

	knownServerKeys = map[string]bool{
		"srvid":       true,
		"id":          true,
		"uuid":        true,
		"crid":        true,
		"status":      true,
		"role":        true,
		"name":        true,
		"hostname":    true,
		"address":     true,
		"description": true,
		"asn":         true,
		"lo4":         true,
		"lo6":         true,
		"gps":         true,
	}
)

// Server representa exatamente as 14 propriedades do manifesto de servidor (sem null).
type Server struct {
	SRVID       string `json:"srvid"`
	ID          int    `json:"id"`
	UUID        string `json:"uuid"`
	CRID        string `json:"crid"`
	Status      string `json:"status"`
	Role        string `json:"role"`
	Name        string `json:"name"`
	Hostname    string `json:"hostname"`
	Address     string `json:"address"`
	Description string `json:"description"`
	ASN         uint32 `json:"asn"`
	Lo4         string `json:"lo4"`
	Lo6         string `json:"lo6"`
	GPS         string `json:"gps"`
}

// Endpoint representa um destino individual extraído de server.address.
type Endpoint struct {
	Host string
	Port int
}

// HostPort formata Host:Port (com colchetes para IPv6).
func (e Endpoint) HostPort() string {
	return net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}

// ValidSRVID valida "001".."999".
func ValidSRVID(s string) bool {
	return reSRVID.MatchString(s)
}

// FormatSRVID deriva "001".."999" para 1..999 ou "" para 0.
func FormatSRVID(id int) string {
	if id < 1 || id > 999 {
		return ""
	}
	return fmt.Sprintf("%03d", id)
}

// ParseSRVID converte "001".."999" no inteiro 1..999.
func ParseSRVID(srvid string) (int, bool) {
	if !reSRVID.MatchString(srvid) {
		return 0, false
	}
	v, err := strconv.Atoi(srvid)
	if err != nil || v < 1 || v > 999 {
		return 0, false
	}
	return v, true
}

// ComputeLoopbacks calcula deterministicamente lo4 e lo6 a partir de id (1..999).
func ComputeLoopbacks(id int) (lo4, lo6 string) {
	if id < 1 || id > 999 {
		return "", ""
	}
	o3 := 252 + id/256
	o4 := id % 256
	lo4 = fmt.Sprintf("169.254.%d.%d", o3, o4)
	lo6 = fmt.Sprintf("fd00:169:254:255::%x", id)
	return lo4, lo6
}

// NormalizeHostname valida e normaliza um hostname/FQDN segundo a RFC 1123.
func NormalizeHostname(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, ".")
	s = strings.ToLower(s)
	if s == "" {
		return "", true
	}
	if len(s) > 253 {
		return "", false
	}
	labels := strings.Split(s, ".")
	allNumericTLD := reAllDigits.MatchString(labels[len(labels)-1])
	if allNumericTLD {
		return "", false
	}
	for _, lbl := range labels {
		if !reDNSLabel.MatchString(lbl) {
			return "", false
		}
	}
	return s, true
}

// parseAddressToken analisa e normaliza um único item de server.address.
func parseAddressToken(raw string) (string, Endpoint, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", Endpoint{}, false
	}

	// Caso 1: IPv6 puro sem porta (ex.: 2001:db8:128::2)
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Is4In6() {
			addr = netip.AddrFrom4(addr.As4())
		}
		canon := addr.String()
		return canon, Endpoint{Host: canon, Port: DefaultKVSyncPort}, true
	}

	// Caso 2: [ipv6]:porta ou host:porta
	if strings.HasPrefix(s, "[") {
		host, portStr, err := net.SplitHostPort(s)
		if err != nil {
			// Talvez [ipv6] sem porta
			if strings.HasSuffix(s, "]") {
				if addr, aErr := netip.ParseAddr(s[1 : len(s)-1]); aErr == nil && addr.Is6() && !addr.Is4In6() {
					canon := addr.String()
					return canon, Endpoint{Host: canon, Port: DefaultKVSyncPort}, true
				}
			}
			return "", Endpoint{}, false
		}
		addr, aErr := netip.ParseAddr(host)
		if aErr != nil || !addr.Is6() || addr.Is4In6() {
			return "", Endpoint{}, false
		}
		port, pErr := parsePort(portStr)
		if pErr != nil {
			return "", Endpoint{}, false
		}
		canonHost := addr.String()
		return fmt.Sprintf("[%s]:%d", canonHost, port), Endpoint{Host: canonHost, Port: port}, true
	}

	// Caso 3: host:porta (com exatamente um ':')
	if strings.Count(s, ":") == 1 {
		host, portStr, err := net.SplitHostPort(s)
		if err != nil {
			return "", Endpoint{}, false
		}
		port, pErr := parsePort(portStr)
		if pErr != nil {
			return "", Endpoint{}, false
		}
		if addr, aErr := netip.ParseAddr(host); aErr == nil && addr.Is4() {
			canonHost := addr.String()
			return fmt.Sprintf("%s:%d", canonHost, port), Endpoint{Host: canonHost, Port: port}, true
		}
		h, ok := NormalizeHostname(host)
		if !ok || h == "" {
			return "", Endpoint{}, false
		}
		return fmt.Sprintf("%s:%d", h, port), Endpoint{Host: h, Port: port}, true
	}

	// Caso 4: DNS sem porta
	if strings.Contains(s, ":") {
		return "", Endpoint{}, false
	}
	h, ok := NormalizeHostname(s)
	if !ok || h == "" {
		return "", Endpoint{}, false
	}
	return h, Endpoint{Host: h, Port: DefaultKVSyncPort}, true
}

func parsePort(s string) (int, error) {
	if s == "" || !reAllDigits.MatchString(s) {
		return 0, errors.New("invalid port")
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, errors.New("port out of range")
	}
	return p, nil
}

// NormalizeAddress normaliza a lista CSV server.address removendo duplicatas e itens inválidos.
func NormalizeAddress(file string, line int, raw string, warn ini.WarnFunc) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool)
	var out []string
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			if warn != nil {
				warn(file, line, "address", "empty address item ignored")
			}
			continue
		}
		canon, _, ok := parseAddressToken(t)
		if !ok {
			if warn != nil {
				warn(file, line, "address", fmt.Sprintf("invalid address item %q ignored", t))
			}
			continue
		}
		if !seen[canon] {
			seen[canon] = true
			out = append(out, canon)
		}
	}
	return strings.Join(out, ",")
}

// ResolveEndpoints converte server.address em lista ordenada de Endpoints.
func ResolveEndpoints(address string, defaultPort int) []Endpoint {
	if defaultPort <= 0 {
		defaultPort = DefaultKVSyncPort
	}
	if strings.TrimSpace(address) == "" {
		return nil
	}
	parts := strings.Split(address, ",")
	var out []Endpoint
	seen := make(map[string]bool)
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		hasExplicitPort := false
		if strings.HasPrefix(t, "[") && strings.Contains(t, "]:") {
			hasExplicitPort = true
		} else if strings.Count(t, ":") == 1 {
			hasExplicitPort = true
		}
		_, ep, ok := parseAddressToken(t)
		if !ok {
			continue
		}
		if !hasExplicitPort {
			ep.Port = defaultPort
		}
		hp := ep.HostPort()
		if !seen[hp] {
			seen[hp] = true
			out = append(out, ep)
		}
	}
	return out
}

func resolveCommonFields(doc *ini.Document, srv *Server, warn ini.WarnFunc) (generatedUUID bool) {
	for _, e := range doc.Entries {
		if !knownServerKeys[e.Key] && warn != nil {
			warn(doc.File, e.Line, e.Key, "unknown server variable ignored")
		}
	}

	// 2. uuid
	srv.UUID = ""
	for _, e := range doc.Values("uuid") {
		if u, ok := ini.ParseCanonicalUUIDv7(e.Value); ok {
			srv.UUID = u
		} else if warn != nil {
			warn(doc.File, e.Line, "uuid", fmt.Sprintf("invalid UUIDv7 %q", e.Value))
		}
	}
	if srv.UUID == "" {
		srv.UUID = ini.NewUUIDv7()
		generatedUUID = true
		if warn != nil {
			warn(doc.File, 0, "uuid", "missing or invalid uuid; generated new UUIDv7 Level3")
		}
	}

	// 3. status & role
	srv.Status = "on"
	for _, e := range doc.Values("status") {
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "on":
			srv.Status = "on"
		case "off":
			srv.Status = "off"
		default:
			if warn != nil {
				warn(doc.File, e.Line, "status", fmt.Sprintf("invalid status %q", e.Value))
			}
		}
	}

	defaultRole := "satellite"
	if srv.ID == 1 {
		defaultRole = "core"
	}
	srv.Role = defaultRole
	for _, e := range doc.Values("role") {
		switch strings.ToLower(strings.TrimSpace(e.Value)) {
		case "core":
			srv.Role = "core"
		case "edge":
			srv.Role = "edge"
		case "satellite", "satelite":
			srv.Role = "satellite"
		default:
			if warn != nil {
				warn(doc.File, e.Line, "role", fmt.Sprintf("invalid role %q", e.Value))
			}
		}
	}

	// 4. name, hostname, address, description, asn
	defaultName := ""
	if srv.ID >= 1 && srv.ID <= 999 {
		defaultName = "srv-" + srv.SRVID
	}
	srv.Name = defaultName
	for _, e := range doc.Values("name") {
		cand := strings.ToLower(strings.TrimSpace(e.Value))
		if reSlug.MatchString(cand) {
			srv.Name = cand
		} else if warn != nil {
			warn(doc.File, e.Line, "name", fmt.Sprintf("invalid name %q", e.Value))
		}
	}

	srv.Hostname = ""
	for _, e := range doc.Values("hostname") {
		if h, ok := NormalizeHostname(e.Value); ok && h != "" {
			srv.Hostname = h
		} else if strings.TrimSpace(e.Value) == "" {
			srv.Hostname = ""
		} else if warn != nil {
			warn(doc.File, e.Line, "hostname", fmt.Sprintf("invalid hostname %q", e.Value))
		}
	}

	srv.Address = ""
	if rawAddr, line, ok := doc.LastRaw("address"); ok {
		srv.Address = NormalizeAddress(doc.File, line, rawAddr, warn)
	}

	srv.Description = ""
	for _, e := range doc.Values("description") {
		if len(e.Value) <= 255 && !ini.HasControlChars(e.Value) && utf8.ValidString(e.Value) {
			srv.Description = e.Value
		} else if warn != nil {
			warn(doc.File, e.Line, "description", "description exceeds 255 bytes or invalid")
		}
	}

	srv.ASN = 0
	for _, e := range doc.Values("asn") {
		v, err := strconv.ParseUint(strings.TrimSpace(e.Value), 10, 64)
		if err != nil || v == 65535 || v >= 4294967295 {
			if warn != nil {
				warn(doc.File, e.Line, "asn", fmt.Sprintf("invalid asn %q", e.Value))
			}
			continue
		}
		srv.ASN = uint32(v)
	}

	// 5. lo4 & lo6 determinísticos
	lo4, lo6 := ComputeLoopbacks(srv.ID)
	for _, e := range doc.Values("lo4") {
		if strings.TrimSpace(e.Value) != lo4 && warn != nil {
			warn(doc.File, e.Line, "lo4", fmt.Sprintf("ignoring non-deterministic lo4 %q (expected %q)", e.Value, lo4))
		}
	}
	for _, e := range doc.Values("lo6") {
		if strings.ToLower(strings.TrimSpace(e.Value)) != lo6 && warn != nil {
			warn(doc.File, e.Line, "lo6", fmt.Sprintf("ignoring non-deterministic lo6 %q (expected %q)", e.Value, lo6))
		}
	}
	srv.Lo4 = lo4
	srv.Lo6 = lo6

	// 6. gps (em server.ini é sobreposto por /etc/gps-location em LoadLocalServer)
	srv.GPS = ""
	for _, e := range doc.Values("gps") {
		if g, ok := ini.NormalizeGPS(e.Value); ok {
			srv.GPS = g
		} else if strings.TrimSpace(e.Value) == "" {
			srv.GPS = ""
		} else if warn != nil {
			warn(doc.File, e.Line, "gps", fmt.Sprintf("invalid gps %q", e.Value))
		}
	}
	return generatedUUID
}

// LoadLocalServer carrega /etc/railapp/server.ini aplicando a leitura obrigatória de /etc/machine-id
// e de /etc/gps-location (ini.GPSLocationPath(), servers.md 3.1.1) e a proteção contra clonagem de VM/disco (seção 5.3).
func LoadLocalServer(serverINIPath, machineIDPath string, persist bool, warn ini.WarnFunc) (Server, error) {
	if serverINIPath == "" {
		serverINIPath = DefaultServerINIPath
	}
	if machineIDPath == "" {
		machineIDPath = DefaultMachineIDPath
	}
	machineCRID, err := ini.ReadStrictMachineID(machineIDPath)
	if err != nil {
		return Server{}, err
	}
	localGPS, err := ini.ReadStrictGPSLocation("")
	if err != nil {
		return Server{}, err
	}

	var doc *ini.Document
	fileExisted := true
	data, readErr := os.ReadFile(serverINIPath)
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			return Server{}, readErr
		}
		fileExisted = false
		doc = &ini.Document{File: serverINIPath}
	} else {
		doc = ini.Parse(serverINIPath, data, warn)
	}

	id := 0
	hasID := false
	for _, e := range doc.Values("id") {
		v, pErr := strconv.Atoi(strings.TrimSpace(e.Value))
		if pErr != nil || v < 0 || v > 999 {
			if warn != nil {
				warn(serverINIPath, e.Line, "id", fmt.Sprintf("invalid id %q", e.Value))
			}
			continue
		}
		id = v
		hasID = true
	}
	_ = hasID

	var fileCRID string
	var hasFileCRID bool
	for _, e := range doc.Values("crid") {
		hasFileCRID = true
		if c, ok := ini.NormalizeCRIDINI(e.Value); ok {
			fileCRID = c
		} else {
			fileCRID = ""
			if warn != nil {
				warn(serverINIPath, e.Line, "crid", fmt.Sprintf("invalid crid %q", e.Value))
			}
		}
	}

	clonedReset := false
	if fileExisted && hasFileCRID && fileCRID != machineCRID {
		if id >= 1 {
			if warn != nil {
				warn(serverINIPath, 0, "crid", fmt.Sprintf("ALERT: server.ini crid (%s) mismatches /etc/machine-id (%s) with id=%d; resetting to unassociated state", fileCRID, machineCRID, id))
			}
			id = 0
			clonedReset = true
		} else {
			if warn != nil {
				warn(serverINIPath, 0, "crid", fmt.Sprintf("server.ini crid (%s) mismatches /etc/machine-id (%s); replacing with machine-id", fileCRID, machineCRID))
			}
		}
	} else if fileExisted && !hasFileCRID && id >= 1 {
		if warn != nil {
			warn(serverINIPath, 0, "crid", "ALERT: server.ini missing crid with id>=1; resetting to unassociated state")
		}
		id = 0
		clonedReset = true
	}

	srvid := FormatSRVID(id)
	for _, e := range doc.Values("srvid") {
		if strings.TrimSpace(e.Value) != srvid && !clonedReset && warn != nil {
			warn(serverINIPath, e.Line, "srvid", fmt.Sprintf("srvid %q diverges from derived %q", e.Value, srvid))
		}
	}

	srv := Server{
		ID:    id,
		SRVID: srvid,
		CRID:  machineCRID,
	}
	genUUID := resolveCommonFields(doc, &srv, warn)
	fileGPS := srv.GPS
	srv.GPS = localGPS
	if clonedReset {
		srv.UUID = ini.NewUUIDv7()
		if srv.Name != "" && strings.HasPrefix(srv.Name, "srv-") {
			srv.Name = ""
		}
	}

	if persist {
		if !fileExisted || clonedReset {
			_ = WriteServerINI(serverINIPath, srv)
		} else if genUUID {
			_ = ini.UpsertKeyInFile(serverINIPath, "uuid", srv.UUID, 0o755, 0o644)
		}
		if fileExisted && !clonedReset && fileGPS != localGPS {
			_ = ini.UpsertKeyInFile(serverINIPath, "gps", localGPS, 0o755, 0o644)
		}
	}

	return srv, nil
}

// ParseInventoryServer analisa um arquivo /etc/railapp/servers/<srvid>.ini.
func ParseInventoryServer(filename, srvid string, data []byte, warn ini.WarnFunc) (Server, error) {
	id, ok := ParseSRVID(srvid)
	if !ok {
		return Server{}, fmt.Errorf("invalid srvid %q", srvid)
	}
	doc := ini.Parse(filename, data, warn)

	for _, e := range doc.Values("id") {
		v, err := strconv.Atoi(strings.TrimSpace(e.Value))
		if err != nil || v != id {
			if warn != nil {
				warn(filename, e.Line, "id", fmt.Sprintf("id %q diverges from filename srvid %s", e.Value, srvid))
			}
		}
	}
	for _, e := range doc.Values("srvid") {
		if strings.TrimSpace(e.Value) != srvid && warn != nil {
			warn(filename, e.Line, "srvid", fmt.Sprintf("srvid %q diverges from filename %s", e.Value, srvid))
		}
	}

	crid := ""
	for _, e := range doc.Values("crid") {
		if c, ok := ini.NormalizeCRIDINI(e.Value); ok {
			crid = c
		} else if warn != nil {
			warn(filename, e.Line, "crid", fmt.Sprintf("invalid crid %q", e.Value))
		}
	}
	if crid == "" && warn != nil {
		warn(filename, 0, "crid", "missing or invalid crid in server inventory")
	}

	srv := Server{
		ID:    id,
		SRVID: srvid,
		CRID:  crid,
	}
	resolveCommonFields(doc, &srv, warn)
	if srv.GPS == "" && warn != nil {
		warn(filename, 0, "gps", "missing or invalid gps in server inventory")
	}
	return srv, nil
}

// LoadServersDir carrega toda a coleção /etc/railapp/servers/<srvid>.ini em ordem crescente.
func LoadServersDir(dir string, warn ini.WarnFunc) (map[string]Server, error) {
	if dir == "" {
		dir = DefaultServersDir
	}
	out := make(map[string]Server)
	files, err := ini.ListINIFiles(dir)
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		base := strings.TrimSuffix(filepath.Base(path), ".ini")
		if !ValidSRVID(base) {
			if warn != nil {
				warn(path, 0, "srvid", fmt.Sprintf("ignoring server file with invalid srvid name %q", filepath.Base(path)))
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
		srv, pErr := ParseInventoryServer(path, base, data, warn)
		if pErr != nil {
			continue
		}
		out[base] = srv
	}
	return out, nil
}

// NormalizeFromStruct valida e normaliza um objeto Server recebido via JSON/kvsync.
func NormalizeFromStruct(in Server, warn ini.WarnFunc) (Server, error) {
	var lines []string
	if in.UUID != "" {
		lines = append(lines, "uuid="+in.UUID)
	}
	if in.CRID != "" {
		lines = append(lines, "crid="+in.CRID)
	}
	lines = append(lines, fmt.Sprintf("id=%d", in.ID))
	if in.SRVID != "" {
		lines = append(lines, "srvid="+in.SRVID)
	}
	if in.Status != "" {
		lines = append(lines, "status="+in.Status)
	}
	if in.Role != "" {
		lines = append(lines, "role="+in.Role)
	}
	if in.Name != "" {
		lines = append(lines, "name="+in.Name)
	}
	if in.Hostname != "" {
		lines = append(lines, "hostname="+in.Hostname)
	}
	if in.Address != "" {
		lines = append(lines, "address="+in.Address)
	}
	if in.Description != "" {
		lines = append(lines, "description="+in.Description)
	}
	lines = append(lines, fmt.Sprintf("asn=%d", in.ASN))
	if in.GPS != "" {
		lines = append(lines, "gps="+in.GPS)
	}
	srvid := in.SRVID
	if srvid == "" && in.ID >= 1 && in.ID <= 999 {
		srvid = FormatSRVID(in.ID)
	}
	return ParseInventoryServer("kvsync:"+srvid, srvid, []byte(strings.Join(lines, "\n")+"\n"), warn)
}

// IsEligible verifica se s é operacionalmente apto (seção 8.2), incluindo ausência de colisão de crid com menor id.
func IsEligible(s Server, inventory map[string]Server) bool {
	if s.Status != "on" {
		return false
	}
	if s.ID < 1 || s.ID > 999 || s.SRVID != FormatSRVID(s.ID) {
		return false
	}
	if _, ok := ini.ParseCanonicalUUIDv7(s.UUID); !ok {
		return false
	}
	if _, ok := ini.NormalizeCRIDINI(s.CRID); !ok || len(s.CRID) != 32 {
		return false
	}
	lo4, lo6 := ComputeLoopbacks(s.ID)
	if s.Lo4 != lo4 || s.Lo6 != lo6 || s.Lo4 == "" || s.Lo6 == "" {
		return false
	}
	for _, other := range inventory {
		if other.Status == "on" && other.ID >= 1 && other.ID < s.ID && other.CRID != "" && other.CRID == s.CRID {
			return false
		}
	}
	return true
}

// FormatINI serializa um Server para o formato .ini plano determinístico.
func FormatINI(s Server) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "uuid=%s\n", s.UUID)
	fmt.Fprintf(&b, "crid=%s\n", s.CRID)
	fmt.Fprintf(&b, "id=%d\n", s.ID)
	fmt.Fprintf(&b, "srvid=%s\n", s.SRVID)
	fmt.Fprintf(&b, "status=%s\n", s.Status)
	fmt.Fprintf(&b, "role=%s\n", s.Role)
	fmt.Fprintf(&b, "name=%s\n", s.Name)
	fmt.Fprintf(&b, "hostname=%s\n", s.Hostname)
	fmt.Fprintf(&b, "address=%s\n", s.Address)
	fmt.Fprintf(&b, "description=%s\n", s.Description)
	fmt.Fprintf(&b, "asn=%d\n", s.ASN)
	fmt.Fprintf(&b, "lo4=%s\n", s.Lo4)
	fmt.Fprintf(&b, "lo6=%s\n", s.Lo6)
	fmt.Fprintf(&b, "gps=%s\n", s.GPS)
	return []byte(b.String())
}

// WriteServerINI grava atomicamente /etc/railapp/server.ini (0644).
func WriteServerINI(path string, s Server) error {
	if path == "" {
		path = DefaultServerINIPath
	}
	return ini.WriteFileAtomic(path, 0o755, 0o644, FormatINI(s))
}

// WriteInventoryINI grava atomicamente /etc/railapp/servers/<srvid>.ini (0644).
func WriteInventoryINI(dir string, s Server) error {
	if dir == "" {
		dir = DefaultServersDir
	}
	if !ValidSRVID(s.SRVID) {
		return fmt.Errorf("cannot write inventory file for invalid srvid %q", s.SRVID)
	}
	path := filepath.Join(dir, s.SRVID+".ini")
	return ini.WriteFileAtomic(path, 0o755, 0o644, FormatINI(s))
}
