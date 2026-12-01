package ini

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/patrickbrandao/go-loghub-uuidv7"
)

// Gen é o gerador concorrente compartilhado de UUIDv7 nível 3 (nanossegundos).
var Gen = uuidv7.NewGenerator()

var (
	reKey       = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	reCRID32    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	reCRIDHyph  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	zeroCRID    = strings.Repeat("0", 32)
)

// WarnFunc recebe notificações de tolerância a falhas na leitura de arquivos .ini.
type WarnFunc func(file string, line int, key string, msg string)

// Entry representa uma linha válida variavel=valor lida de um arquivo .ini.
type Entry struct {
	Line  int
	Key   string
	Value string
}

// Document armazena as entradas válidas preservando a ordem original do arquivo.
type Document struct {
	File    string
	Entries []Entry
}

// Values retorna todas as ocorrências válidas de uma chave na ordem do arquivo.
func (d *Document) Values(key string) []Entry {
	var out []Entry
	for _, e := range d.Entries {
		if e.Key == key {
			out = append(out, e)
		}
	}
	return out
}

// LastRaw retorna a última ocorrência sintaticamente válida de key (ou "", false).
func (d *Document) LastRaw(key string) (string, int, bool) {
	for i := len(d.Entries) - 1; i >= 0; i-- {
		if d.Entries[i].Key == key {
			return d.Entries[i].Value, d.Entries[i].Line, true
		}
	}
	return "", 0, false
}

// HasControlChars informa se s contém U+0000..U+001F ou U+007F.
func HasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b <= 0x1f || b == 0x7f {
			return true
		}
	}
	return false
}

func trimWS(s string) string {
	return strings.Trim(s, " \t")
}

func stripMatchingQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// Parse analisa um documento .ini plano (sectionless) em UTF-8.
func Parse(filename string, data []byte, warn WarnFunc) *Document {
	doc := &Document{File: filename}
	if !utf8.Valid(data) && warn != nil {
		warn(filename, 0, "", "invalid UTF-8 sequence detected")
	}
	text := string(data)
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	seen := make(map[string]int)
	for idx, rawLine := range lines {
		lineNo := idx + 1
		trimmed := trimWS(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			if warn != nil {
				warn(filename, lineNo, "", "section headers are not supported and ignored")
			}
			continue
		}
		eq := strings.IndexByte(rawLine, '=')
		if eq < 0 {
			if warn != nil {
				warn(filename, lineNo, "", "line missing '=' ignored")
			}
			continue
		}
		key := trimWS(rawLine[:eq])
		val := stripMatchingQuotes(trimWS(rawLine[eq+1:]))
		if HasControlChars(key) || !reKey.MatchString(key) {
			if warn != nil {
				warn(filename, lineNo, key, "invalid variable name ignored")
			}
			continue
		}
		if HasControlChars(val) || !utf8.ValidString(val) {
			if warn != nil {
				warn(filename, lineNo, key, "value contains control characters or invalid UTF-8")
			}
			continue
		}
		if prevLine, dup := seen[key]; dup && warn != nil {
			warn(filename, lineNo, key, fmt.Sprintf("duplicate key (previous at line %d)", prevLine))
		}
		seen[key] = lineNo
		doc.Entries = append(doc.Entries, Entry{
			Line:  lineNo,
			Key:   key,
			Value: val,
		})
	}
	return doc
}

// ParseFile lê e analisa um arquivo .ini do disco.
func ParseFile(path string, warn WarnFunc) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(path, data, warn), nil
}

// ListINIFiles retorna os caminhos absolutos ordenados lexicograficamente pelo nome base
// de todos os arquivos regulares (ou symlinks para arquivos regulares) terminados em ".ini"
// que não comecem por ".". Se dir não existir, retorna slice vazio sem erro.
func ListINIFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".ini") {
			continue
		}
		full := filepath.Join(dir, name)
		info, statErr := os.Stat(full) // segue symlinks
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(dir, n)
	}
	return out, nil
}

// WriteFileAtomic grava content de forma atômica usando arquivo temporário oculto no mesmo diretório.
func WriteFileAtomic(path string, dirPerm, filePerm os.FileMode, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	if dirPerm == 0o700 {
		_ = os.Chmod(dir, dirPerm)
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmpName := fmt.Sprintf(".%s.tmp-%s", filepath.Base(path), hex.EncodeToString(rnd[:]))
	tmpPath := filepath.Join(dir, tmpName)

	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm)
	if err != nil {
		return err
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Chmod(filePerm); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// UpsertKeyInFile atualiza ou insere key=value em um arquivo .ini existente preservando linhas e comentários.
func UpsertKeyInFile(path, key, value string, dirPerm, filePerm os.FileMode) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WriteFileAtomic(path, dirPerm, filePerm, []byte(fmt.Sprintf("%s=%s\n", key, value)))
		}
		return err
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	replaced := false
	var out []string
	for _, line := range lines {
		trimmed := trimWS(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, ";") && !strings.HasPrefix(trimmed, "[") {
			if eq := strings.IndexByte(line, '='); eq >= 0 {
				k := trimWS(line[:eq])
				if k == key {
					if !replaced {
						out = append(out, fmt.Sprintf("%s=%s", key, value))
						replaced = true
					}
					continue
				}
			}
		}
		out = append(out, line)
	}
	if !replaced {
		// Insere no topo (após comentários iniciais) para manter uuid fácil de ler.
		insertAt := 0
		for insertAt < len(out) {
			t := trimWS(out[insertAt])
			if strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") {
				insertAt++
			} else {
				break
			}
		}
		newOut := make([]string, 0, len(out)+1)
		newOut = append(newOut, out[:insertAt]...)
		newOut = append(newOut, fmt.Sprintf("%s=%s", key, value))
		newOut = append(newOut, out[insertAt:]...)
		out = newOut
	}
	joined := strings.Join(out, "\n")
	if !strings.HasSuffix(joined, "\n") {
		joined += "\n"
	}
	return WriteFileAtomic(path, dirPerm, filePerm, []byte(joined))
}

// NewUUIDv7 gera um UUIDv7 canônico em nível 3 (nanossegundos) em minúsculas.
func NewUUIDv7() string {
	return Gen.GenerateString(uuidv7.Level3)
}

// ParseCanonicalUUIDv7 valida estritamente o formato canônico de 36 chars e IsValid() (v7 + RFC 9562).
func ParseCanonicalUUIDv7(s string) (string, bool) {
	u, err := uuidv7.FromString(strings.TrimSpace(s))
	if err != nil || !u.IsValid() {
		return "", false
	}
	return u.String(), true
}

// ParseBoolINI interpreta true/false/on/off/1/0 (case-insensitive).
func ParseBoolINI(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "on", "1":
		return true, true
	case "false", "off", "0":
		return false, true
	default:
		return false, false
	}
}

// ReadStrictMachineID lê exclusivamente a primeira linha de path (ex.: /etc/machine-id)
// e exige 32 hexadecimais não zerados, sem aceitar hifens nem fallback.
func ReadStrictMachineID(path string) (string, error) {
	if path == "" {
		path = "/etc/machine-id"
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read machine-id %s: %w", path, err)
	}
	line := string(data)
	line = strings.TrimPrefix(line, "\uFEFF")
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = line[:idx]
	}
	crid := strings.ToLower(strings.TrimSpace(line))
	if !reCRID32.MatchString(crid) || crid == zeroCRID {
		return "", fmt.Errorf("invalid machine-id in %s: must be 32 non-zero hex chars", path)
	}
	return crid, nil
}

// DefaultGPSLocationPath é o arquivo obrigatório com a posição geográfica do servidor (servers.md 3.1.1).
const DefaultGPSLocationPath = "/etc/gps-location"

var reGPS = regexp.MustCompile(`^(-?[0-9]{1,2}(?:\.[0-9]{1,15})?),(-?[0-9]{1,3}(?:\.[0-9]{1,15})?)$`)

// GPSLocationPath retorna o caminho de /etc/gps-location, substituível por GPS_LOCATION_FILE.
func GPSLocationPath() string {
	if p := strings.TrimSpace(os.Getenv("GPS_LOCATION_FILE")); p != "" {
		return p
	}
	return DefaultGPSLocationPath
}

// NormalizeGPS valida "<latitude>,<longitude>" em graus decimais (lat -90..90, lon -180..180,
// diferente de 0,0), removendo espaços ao redor da vírgula e preservando os dígitos declarados.
func NormalizeGPS(raw string) (string, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) != 2 {
		return "", false
	}
	s := strings.TrimSpace(parts[0]) + "," + strings.TrimSpace(parts[1])
	m := reGPS.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	lat, errLat := strconv.ParseFloat(m[1], 64)
	lon, errLon := strconv.ParseFloat(m[2], 64)
	if errLat != nil || errLon != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return "", false
	}
	if lat == 0 && lon == 0 {
		return "", false
	}
	return s, true
}

// ReadStrictGPSLocation lê exclusivamente a primeira linha de path (padrão GPSLocationPath())
// e exige uma posição "<latitude>,<longitude>" válida, sem fallback.
func ReadStrictGPSLocation(path string) (string, error) {
	if path == "" {
		path = GPSLocationPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read gps-location %s: %w", path, err)
	}
	line := strings.TrimPrefix(string(data), "\uFEFF")
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = line[:idx]
	}
	gps, ok := NormalizeGPS(line)
	if !ok {
		return "", fmt.Errorf("invalid gps-location in %s: expected \"<latitude>,<longitude>\" in decimal degrees (e.g. -23.550520,-46.633308)", path)
	}
	return gps, nil
}

// NormalizeCRIDINI normaliza crid vindo de arquivos .ini (aceita maiúsculas e formato 8-4-4-4-12).
func NormalizeCRIDINI(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if reCRIDHyph.MatchString(s) {
		s = strings.ReplaceAll(s, "-", "")
	}
	if !reCRID32.MatchString(s) || s == zeroCRID {
		return "", false
	}
	return s, true
}
