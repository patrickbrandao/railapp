package kvsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/patrickbrandao/go-loghub-uuidv7"
	"github.com/patrickbrandao/railapp/pkg/ini"
)

const (
	MaxEnvelopeBytes = 262144 // 256 KiB
	MaxBatchSize     = 500
	MaxStep          = 32
	DefaultKeysLimit = 1000
	MaxKeysLimit     = 10000
	DefaultPort      = 48100
)

var (
	reSpace = regexp.MustCompile(`^[a-z0-9.-]{1,64}$`)
	reType  = regexp.MustCompile(`^kvsync(\.[a-z0-9_-]+)*$`)
	reDur   = regexp.MustCompile(`^([0-9]+[smhdw])+$`)
	reNum   = regexp.MustCompile(`^[0-9]+$`)
	reUnit  = regexp.MustCompile(`([0-9]+)([smhdw])`)
)

// EventTime representa o instante do fato no envelope LogHub.
type EventTime struct {
	UTS int64  `json:"uts"`
	Sub int64  `json:"sub"`
	ISO string `json:"iso"`
}

// Payload representa o registro kvsync dentro do envelope LogHub.
type Payload struct {
	Workspace string          `json:"workspace"`
	Key       string          `json:"key"`
	Status    int             `json:"status"`
	Value     json.RawMessage `json:"value"`
}

// Envelope representa exatamente os 9 campos obrigatórios do envelope LogHub.
type Envelope struct {
	UUID    string    `json:"uuid"`
	From    string    `json:"from"`
	Space   string    `json:"space"`
	Type    string    `json:"type"`
	Level   int       `json:"level"`
	SID     int64     `json:"sid"`
	Step    int       `json:"step"`
	Event   EventTime `json:"event"`
	Payload Payload   `json:"payload"`
}

// ValidWorkspace valida ^[a-z0-9.-]{1,64}$ sem segmentos vazios ("..").
func ValidWorkspace(ws string) bool {
	if !reSpace.MatchString(ws) {
		return false
	}
	if strings.HasPrefix(ws, ".") || strings.HasSuffix(ws, ".") || strings.Contains(ws, "..") {
		return false
	}
	return true
}

// ValidType valida ^kvsync(\.[a-z0-9_-]+)*$ até 64 chars.
func ValidType(t string) bool {
	return len(t) >= 6 && len(t) <= 64 && reType.MatchString(t)
}

// ValidKey valida chave UTF-8 de 1 a 255 bytes sem caracteres de controle.
func ValidKey(k string) bool {
	if len(k) < 1 || len(k) > 255 || !utf8.ValidString(k) {
		return false
	}
	return !ini.HasControlChars(k)
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil || m == nil {
		return false
	}
	return true
}

// NewOriginEnvelope constrói um envelope LogHub originado localmente com uuid nível 3 e event sincronizado.
func NewOriginEnvelope(agentUUID, workspace, key, envType string, status int, sid int64, value any) (Envelope, error) {
	if envType == "" {
		envType = "kvsync"
	}
	now := time.Now().UTC()
	verUUID := ini.Gen.GenerateAt(uuidv7.Level3, now).String()

	var valRaw json.RawMessage
	switch v := value.(type) {
	case nil:
		valRaw = json.RawMessage(`{}`)
	case json.RawMessage:
		if len(bytes.TrimSpace(v)) == 0 {
			valRaw = json.RawMessage(`{}`)
		} else {
			valRaw = v
		}
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return Envelope{}, err
		}
		valRaw = b
	}

	env := Envelope{
		UUID:  verUUID,
		From:  strings.ToLower(strings.TrimSpace(agentUUID)),
		Space: workspace,
		Type:  envType,
		Level: 9,
		SID:   sid,
		Step:  0,
		Event: EventTime{
			UTS: now.Unix(),
			Sub: int64(now.Nanosecond()),
			ISO: now.Format("2006-01-02T15:04:05.000Z"),
		},
		Payload: Payload{
			Workspace: workspace,
			Key:       key,
			Status:    status,
			Value:     valRaw,
		},
	}
	if _, err := ValidateEnvelopeStrict(env); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

// ParseAndValidateRaw decodifica JSON bruto garantindo os 9 campos exatos na raiz e 4 campos no payload.
func ParseAndValidateRaw(raw []byte) (Envelope, int64, error) {
	if len(raw) > MaxEnvelopeBytes {
		return Envelope{}, 0, errors.New("envelope_too_large")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return Envelope{}, 0, errors.New("invalid_json")
	}
	if len(top) != 9 {
		return Envelope{}, 0, errors.New("envelope_fields_mismatch")
	}
	reqTop := []string{"uuid", "from", "space", "type", "level", "sid", "step", "event", "payload"}
	for _, f := range reqTop {
		if _, ok := top[f]; !ok {
			return Envelope{}, 0, fmt.Errorf("missing_field_%s", f)
		}
	}

	var plMap map[string]json.RawMessage
	if err := json.Unmarshal(top["payload"], &plMap); err != nil || plMap == nil {
		return Envelope{}, 0, errors.New("invalid_payload")
	}
	if len(plMap) != 4 {
		return Envelope{}, 0, errors.New("payload_fields_mismatch")
	}
	for _, f := range []string{"workspace", "key", "status", "value"} {
		if _, ok := plMap[f]; !ok {
			return Envelope{}, 0, fmt.Errorf("payload.%s_missing", f)
		}
	}

	var evMap map[string]json.RawMessage
	if err := json.Unmarshal(top["event"], &evMap); err != nil || evMap == nil {
		return Envelope{}, 0, errors.New("invalid_event")
	}
	for _, f := range []string{"uts", "sub", "iso"} {
		if _, ok := evMap[f]; !ok {
			return Envelope{}, 0, fmt.Errorf("event.%s_missing", f)
		}
	}

	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, 0, errors.New("invalid_envelope_types")
	}
	tsSec, err := ValidateEnvelopeStrict(env)
	if err != nil {
		return Envelope{}, 0, err
	}
	// Normaliza uuid e from para minúsculas canônicas
	u, _ := uuidv7.FromString(env.UUID)
	f, _ := uuidv7.FromString(env.From)
	env.UUID = u.String()
	env.From = f.String()
	return env, tsSec, nil
}

// ValidateEnvelopeStrict valida as regras semânticas da seção 4 e seção 6 item 1, devolvendo o segundo Unix da versão.
func ValidateEnvelopeStrict(env Envelope) (int64, error) {
	u, err := uuidv7.FromString(strings.TrimSpace(env.UUID))
	if err != nil || !u.IsValid() {
		return 0, errors.New("invalid_uuid")
	}
	ts, ok := u.Timestamp()
	if !ok {
		return 0, errors.New("invalid_uuid_timestamp")
	}

	fromU, err := uuidv7.FromString(strings.TrimSpace(env.From))
	if err != nil || !fromU.IsValid() {
		return 0, errors.New("invalid_from")
	}

	if !ValidWorkspace(env.Space) {
		return 0, errors.New("invalid_space")
	}
	if !ValidType(env.Type) {
		return 0, errors.New("invalid_type")
	}
	if env.Level != 9 {
		return 0, errors.New("invalid_level")
	}
	if env.SID < 0 {
		return 0, errors.New("invalid_sid")
	}
	if env.Step < 0 {
		return 0, errors.New("invalid_step")
	}
	if env.Event.Sub < 0 || env.Event.Sub > 999999999 || strings.TrimSpace(env.Event.ISO) == "" {
		return 0, errors.New("invalid_event")
	}
	if !ValidWorkspace(env.Payload.Workspace) {
		return 0, errors.New("invalid_payload_workspace")
	}
	if env.Payload.Workspace != env.Space {
		return 0, errors.New("workspace_mismatch")
	}
	if !ValidKey(env.Payload.Key) {
		return 0, errors.New("invalid_payload_key")
	}
	if env.Payload.Status < 0 {
		return 0, errors.New("invalid_payload_status")
	}
	if !isJSONObject(env.Payload.Value) {
		return 0, errors.New("invalid_payload_value")
	}
	return ts.Unix(), nil
}

// RelayCopy cria uma cópia para repasse (step+1, from=relayAgentUUID).
func RelayCopy(env Envelope, relayAgentUUID string) (Envelope, bool) {
	nextStep := env.Step + 1
	if nextStep >= MaxStep {
		return Envelope{}, false
	}
	cp := env
	cp.Step = nextStep
	cp.From = relayAgentUUID
	return cp, true
}

// ParseDurationSeconds analisa durações da seção 8 (ex.: "90", "30m", "1d12h").
func ParseDurationSeconds(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty_duration")
	}
	if reNum.MatchString(s) {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v < 0 {
			return 0, errors.New("invalid_duration")
		}
		return v, nil
	}
	if !reDur.MatchString(s) {
		return 0, errors.New("invalid_duration")
	}
	matches := reUnit.FindAllStringSubmatch(s, -1)
	var total int64
	for _, m := range matches {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return 0, errors.New("invalid_duration")
		}
		var mult int64 = 1
		switch m[2] {
		case "s":
			mult = 1
		case "m":
			mult = 60
		case "h":
			mult = 3600
		case "d":
			mult = 86400
		case "w":
			mult = 604800
		}
		total += n * mult
	}
	return total, nil
}

// ResolveTimeRange resolve from, to e last (seção 8) retornando fromSec, toSecPtr e os limites UUIDv7 [loUUID, hiUUID).
func ResolveTimeRange(fromStr, toStr, lastStr string, now time.Time) (fromSec int64, toSec *int64, loUUID string, hiUUID string, err error) {
	if strings.TrimSpace(lastStr) != "" {
		dur, dErr := ParseDurationSeconds(lastStr)
		if dErr != nil {
			return 0, nil, "", "", dErr
		}
		end := now.UTC().Unix()
		start := end - dur
		if start < 0 {
			start = 0
		}
		fromSec = start
		toSec = &end
	} else {
		if strings.TrimSpace(fromStr) != "" {
			v, fErr := strconv.ParseInt(strings.TrimSpace(fromStr), 10, 64)
			if fErr != nil || v < 0 {
				return 0, nil, "", "", errors.New("invalid_from")
			}
			fromSec = v
		}
		if strings.TrimSpace(toStr) != "" {
			v, tErr := strconv.ParseInt(strings.TrimSpace(toStr), 10, 64)
			if tErr != nil || v < 0 {
				return 0, nil, "", "", errors.New("invalid_to")
			}
			toSec = &v
		}
	}

	loUUID = uuidv7.MinAt(uuidv7.Level3, time.Unix(fromSec, 0).UTC()).String()
	if toSec != nil {
		hiUUID = uuidv7.MinAt(uuidv7.Level3, time.Unix(*toSec+1, 0).UTC()).String()
	}
	return fromSec, toSec, loUUID, hiUUID, nil
}
