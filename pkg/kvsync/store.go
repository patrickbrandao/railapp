package kvsync

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// IngestResultCode representa os valores de result em POST /log (inserted, exists, refused, invalid).
type IngestResultCode string

const (
	ResultInserted IngestResultCode = "inserted"
	ResultExists   IngestResultCode = "exists"
	ResultRefused  IngestResultCode = "refused"
	ResultInvalid  IngestResultCode = "invalid"
)

// IngestOutcome descreve o resultado do processamento de um envelope.
type IngestOutcome struct {
	UUID       *string          `json:"uuid"`
	Result     IngestResultCode `json:"result"`
	Reason     string           `json:"reason,omitempty"`
	KeyUpdated bool             `json:"-"`
	Envelope   Envelope         `json:"-"`
}

// WorkspaceInfo modela GET /v1/ws/{ws}.
type WorkspaceInfo struct {
	Workspace     string        `json:"workspace"`
	Keys          int           `json:"keys"`
	KeysActive    int           `json:"keys_active"`
	LogCount      int           `json:"log_count"`
	LastVersion   *string       `json:"last_version"`
	LastReceived  *LastReceived `json:"last_received"`
	BaseTimestamp int64         `json:"base_timestamp"`
}

// LastReceived modela last_received em WorkspaceInfo.
type LastReceived struct {
	Version    string `json:"version"`
	ReceivedAt int64  `json:"received_at"`
}

// KeyItem modela um item de GET /v1/ws/{ws}/keys.
type KeyItem struct {
	Key      string          `json:"key"`
	Version  string          `json:"version"`
	Status   int             `json:"status"`
	Envelope json.RawMessage `json:"envelope,omitempty"`
}

// LogItem modela um item de GET /v1/ws/{ws}/log.
type LogItem struct {
	Version    string          `json:"version"`
	Key        string          `json:"key"`
	Status     int             `json:"status"`
	ReceivedAt int64           `json:"received_at"`
	Envelope   json.RawMessage `json:"envelope,omitempty"`
}

// VersionItem modela um item de GET /v1/ws/{ws}/versions/{key}.
type VersionItem struct {
	Version  string          `json:"version"`
	Status   int             `json:"status"`
	Envelope json.RawMessage `json:"envelope,omitempty"`
}

// HashResponse modela GET /v1/ws/{ws}/hash.
type HashResponse struct {
	From       int64   `json:"from"`
	To         *int64  `json:"to"`
	Count      int     `json:"count"`
	Hash       string  `json:"hash"`
	MinVersion *string `json:"min_version"`
	MaxVersion *string `json:"max_version"`
}

// PeerConfig modela uma linha da tabela global peers.
type PeerConfig struct {
	Name       string   `json:"name"`
	Scheme     string   `json:"scheme"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Token      string   `json:"token,omitempty"`
	Enabled    bool     `json:"enabled"`
	Workspaces []string `json:"workspaces"`
}

// KeyChangeHook é disparado quando o valor vigente de uma chave avança em kv_<id>_keys.
type KeyChangeHook func(workspace, key, version string, status int, value json.RawMessage)

// Store gerencia o banco SQLite do kvsync.
type Store struct {
	mu            sync.Mutex
	db            *sql.DB
	baseTimestamp int64
	maxKeysLimit  int
	wsIDs         map[string]int64
	wsBaseTS      map[string]int64
	hooksMu       sync.RWMutex
	hooks         []KeyChangeHook
}

// OpenStore abre ou cria o banco SQLite em dbPath (ou ":memory:").
func OpenStore(dbPath string, defaultBaseTS int64) (*Store, error) {
	dsn := dbPath
	if dbPath != ":memory:" && !strings.Contains(dbPath, "?") {
		dsn = dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	s := &Store{
		db:            db,
		baseTimestamp: defaultBaseTS,
		maxKeysLimit:  MaxKeysLimit,
		wsIDs:         make(map[string]int64),
		wsBaseTS:      make(map[string]int64),
	}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) initSchema() error {
	ddl := `
CREATE TABLE IF NOT EXISTS workspaces (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	created_at INTEGER NOT NULL,
	base_timestamp INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS peers (
	name TEXT PRIMARY KEY,
	scheme TEXT NOT NULL DEFAULT 'http',
	host TEXT NOT NULL,
	port INTEGER NOT NULL DEFAULT 48100,
	token TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	workspaces TEXT NOT NULL DEFAULT '*'
);`
	if _, err := s.db.Exec(ddl); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT id, name, base_timestamp FROM workspaces`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		var bts int64
		if err := rows.Scan(&id, &name, &bts); err != nil {
			return err
		}
		s.wsIDs[name] = id
		s.wsBaseTS[name] = bts
	}
	return rows.Err()
}

// Close fecha o banco SQLite.
func (s *Store) Close() error {
	return s.db.Close()
}

// OnKeyChange registra um callback executado sempre que o valor vigente de uma chave muda.
func (s *Store) OnKeyChange(fn KeyChangeHook) {
	s.hooksMu.Lock()
	defer s.hooksMu.Unlock()
	s.hooks = append(s.hooks, fn)
}

func (s *Store) ensureWorkspaceLocked(ws string) (int64, int64, error) {
	if id, ok := s.wsIDs[ws]; ok {
		return id, s.wsBaseTS[ws], nil
	}
	now := time.Now().UTC().Unix()
	res, err := s.db.Exec(`INSERT INTO workspaces (name, created_at, base_timestamp) VALUES (?, ?, ?)`, ws, now, s.baseTimestamp)
	if err != nil {
		return 0, 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, 0, err
	}
	logTbl := fmt.Sprintf("kv_%d_log", id)
	keyTbl := fmt.Sprintf("kv_%d_keys", id)
	ddl := fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s (
	version TEXT PRIMARY KEY,
	key TEXT NOT NULL,
	status INTEGER NOT NULL,
	envelope TEXT NOT NULL,
	received_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_%s_key_ver ON %s (key, version);
CREATE TABLE IF NOT EXISTS %s (
	key TEXT PRIMARY KEY,
	last_version TEXT NOT NULL,
	status INTEGER NOT NULL,
	envelope TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_%s_ver ON %s (last_version);
`, logTbl, logTbl, logTbl, keyTbl, keyTbl, keyTbl)
	if _, err := s.db.Exec(ddl); err != nil {
		return 0, 0, err
	}
	s.wsIDs[ws] = id
	s.wsBaseTS[ws] = s.baseTimestamp
	return id, s.baseTimestamp, nil
}

// EnsureWorkspace garante que o workspace exista no banco.
func (s *Store) EnsureWorkspace(ws string) error {
	if !ValidWorkspace(ws) {
		return errors.New("invalid_workspace")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, err := s.ensureWorkspaceLocked(ws)
	return err
}

// IngestRaw valida e processa um envelope bruto seguindo os passos 1..7 da seção 6.
func (s *Store) IngestRaw(raw []byte, expectedWS string) IngestOutcome {
	// Extrai uuid se possível para compor a resposta mesmo em recusas
	var peek struct {
		UUID *string `json:"uuid"`
	}
	_ = json.Unmarshal(raw, &peek)

	env, tsSec, err := ParseAndValidateRaw(raw)
	if err != nil {
		return IngestOutcome{UUID: peek.UUID, Result: ResultInvalid, Reason: err.Error()}
	}
	if expectedWS != "" && (env.Space != expectedWS || env.Payload.Workspace != expectedWS) {
		u := env.UUID
		return IngestOutcome{UUID: &u, Result: ResultInvalid, Reason: "workspace_mismatch"}
	}
	return s.IngestEnvelope(env, tsSec)
}

// IngestEnvelope processa um Envelope já validado estruturalmente (passos 2..7 da seção 6).
func (s *Store) IngestEnvelope(env Envelope, tsSec int64) IngestOutcome {
	uStr := env.UUID
	if env.Step >= MaxStep {
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "max_step_exceeded"}
	}

	envBytes, err := json.Marshal(env)
	if err != nil {
		return IngestOutcome{UUID: &uStr, Result: ResultInvalid, Reason: "marshal_error"}
	}

	s.mu.Lock()
	wsID, wsBase, err := s.ensureWorkspaceLocked(env.Space)
	if err != nil {
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "storage_error"}
	}
	effBase := s.baseTimestamp
	if wsBase > effBase {
		effBase = wsBase
	}
	if tsSec < effBase {
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "below_base_timestamp"}
	}

	logTbl := fmt.Sprintf("kv_%d_log", wsID)
	keyTbl := fmt.Sprintf("kv_%d_keys", wsID)

	tx, err := s.db.Begin()
	if err != nil {
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "tx_error"}
	}

	var existing int
	err = tx.QueryRow(fmt.Sprintf(`SELECT 1 FROM %s WHERE version = ?`, logTbl), env.UUID).Scan(&existing)
	if err == nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultExists}
	} else if !errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "db_query_error"}
	}

	nowSec := time.Now().UTC().Unix()
	if _, err := tx.Exec(
		fmt.Sprintf(`INSERT INTO %s (version, key, status, envelope, received_at) VALUES (?, ?, ?, ?, ?)`, logTbl),
		env.UUID, env.Payload.Key, env.Payload.Status, string(envBytes), nowSec,
	); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "db_insert_error"}
	}

	var curLastVer string
	keyUpdated := false
	err = tx.QueryRow(fmt.Sprintf(`SELECT last_version FROM %s WHERE key = ?`, keyTbl), env.Payload.Key).Scan(&curLastVer)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.Exec(
			fmt.Sprintf(`INSERT INTO %s (key, last_version, status, envelope) VALUES (?, ?, ?, ?)`, keyTbl),
			env.Payload.Key, env.UUID, env.Payload.Status, string(envBytes),
		); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "db_key_insert_error"}
		}
		keyUpdated = true
	} else if err == nil && env.UUID > curLastVer {
		if _, err := tx.Exec(
			fmt.Sprintf(`UPDATE %s SET last_version = ?, status = ?, envelope = ? WHERE key = ?`, keyTbl),
			env.UUID, env.Payload.Status, string(envBytes), env.Payload.Key,
		); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "db_key_update_error"}
		}
		keyUpdated = true
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "db_key_query_error"}
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return IngestOutcome{UUID: &uStr, Result: ResultRefused, Reason: "tx_commit_error"}
	}
	s.mu.Unlock()

	if keyUpdated {
		s.hooksMu.RLock()
		hooks := append([]KeyChangeHook(nil), s.hooks...)
		s.hooksMu.RUnlock()
		for _, fn := range hooks {
			fn(env.Space, env.Payload.Key, env.UUID, env.Payload.Status, env.Payload.Value)
		}
	}

	return IngestOutcome{
		UUID:       &uStr,
		Result:     ResultInserted,
		KeyUpdated: keyUpdated,
		Envelope:   env,
	}
}

func (s *Store) workspaceStatsLocked(ws string, id int64, bts int64) (WorkspaceInfo, error) {
	info := WorkspaceInfo{
		Workspace:     ws,
		BaseTimestamp: bts,
	}
	logTbl := fmt.Sprintf("kv_%d_log", id)
	keyTbl := fmt.Sprintf("kv_%d_keys", id)

	_ = s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s`, keyTbl)).Scan(&info.Keys)
	_ = s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE status > 0`, keyTbl)).Scan(&info.KeysActive)
	_ = s.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM %s`, logTbl)).Scan(&info.LogCount)
	if info.LogCount > 0 {
		var maxVer string
		if err := s.db.QueryRow(fmt.Sprintf(`SELECT MAX(version) FROM %s`, logTbl)).Scan(&maxVer); err == nil && maxVer != "" {
			info.LastVersion = &maxVer
		}
		var lr LastReceived
		if err := s.db.QueryRow(fmt.Sprintf(`SELECT version, received_at FROM %s ORDER BY rowid DESC LIMIT 1`, logTbl)).Scan(&lr.Version, &lr.ReceivedAt); err == nil {
			info.LastReceived = &lr
		}
	}
	return info, nil
}

// ListWorkspaces devolve todos os workspaces cadastrados.
func (s *Store) ListWorkspaces() ([]WorkspaceInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, name, base_timestamp FROM workspaces ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	type wsRow struct {
		id   int64
		name string
		bts  int64
	}
	var list []wsRow
	for rows.Next() {
		var r wsRow
		if err := rows.Scan(&r.id, &r.name, &r.bts); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()

	out := make([]WorkspaceInfo, 0, len(list))
	for _, r := range list {
		st, err := s.workspaceStatsLocked(r.name, r.id, r.bts)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// GetWorkspace devolve as informações de um workspace (retornando zerado se ainda não tiver registros).
func (s *Store) GetWorkspace(ws string) (WorkspaceInfo, error) {
	if !ValidWorkspace(ws) {
		return WorkspaceInfo{}, errors.New("invalid_workspace")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		return WorkspaceInfo{Workspace: ws, BaseTimestamp: s.baseTimestamp}, nil
	}
	return s.workspaceStatsLocked(ws, id, s.wsBaseTS[ws])
}

// KeysQuery define os filtros de GET /v1/ws/{ws}/keys.
type KeysQuery struct {
	Prefix          string
	IncludeDeleted  bool
	StatusFilter    *int
	OrderByVersion  bool
	Desc            bool
	After           string
	Limit           int
	IncludeEnvelope bool
}

// ListKeys lista as chaves vigentes de um workspace.
func (s *Store) ListKeys(ws string, q KeysQuery) ([]KeyItem, *string, error) {
	if !ValidWorkspace(ws) {
		return nil, nil, errors.New("invalid_workspace")
	}
	limit := q.Limit
	if limit < 0 {
		return nil, nil, errors.New("invalid_limit")
	}
	if limit == 0 || limit > s.maxKeysLimit {
		limit = s.maxKeysLimit
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		return []KeyItem{}, nil, nil
	}
	keyTbl := fmt.Sprintf("kv_%d_keys", id)

	var conds []string
	var args []any
	if q.Prefix != "" {
		conds = append(conds, `key >= ? AND key < ?`)
		// Prefixo exato sem curingas LIKE (% ou _)
		args = append(args, q.Prefix, prefixUpperBound(q.Prefix))
	}
	if q.StatusFilter != nil {
		conds = append(conds, `status = ?`)
		args = append(args, *q.StatusFilter)
	} else if !q.IncludeDeleted {
		conds = append(conds, `status > 0`)
	}

	orderCol := "key"
	if q.OrderByVersion {
		orderCol = "last_version"
	}
	if q.After != "" {
		if q.Desc {
			conds = append(conds, fmt.Sprintf(`%s < ?`, orderCol))
		} else {
			conds = append(conds, fmt.Sprintf(`%s > ?`, orderCol))
		}
		args = append(args, q.After)
	}

	dir := "ASC"
	if q.Desc {
		dir = "DESC"
	}
	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = "WHERE " + strings.Join(conds, " AND ")
	}
	query := fmt.Sprintf(`SELECT key, last_version, status, envelope FROM %s %s ORDER BY %s %s LIMIT ?`,
		keyTbl, whereSQL, orderCol, dir)
	args = append(args, limit+1)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	items := make([]KeyItem, 0)
	for rows.Next() {
		var k, ver, envStr string
		var st int
		if err := rows.Scan(&k, &ver, &st, &envStr); err != nil {
			return nil, nil, err
		}
		it := KeyItem{Key: k, Version: ver, Status: st}
		if q.IncludeEnvelope {
			it.Envelope = json.RawMessage(envStr)
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var next *string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		cur := last.Key
		if q.OrderByVersion {
			cur = last.Version
		}
		next = &cur
	}
	return items, next, nil
}

func prefixUpperBound(pfx string) string {
	b := []byte(pfx)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1])
		}
	}
	return pfx + "\xff"
}

// GetKey devolve o envelope vigente de uma chave (ou nil, false se ausente ou deletada sem includeDeleted).
func (s *Store) GetKey(ws, key string, includeDeleted bool) (Envelope, json.RawMessage, bool, error) {
	if !ValidWorkspace(ws) {
		return Envelope{}, nil, false, errors.New("invalid_workspace")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		return Envelope{}, nil, false, nil
	}
	keyTbl := fmt.Sprintf("kv_%d_keys", id)
	var status int
	var envStr string
	err := s.db.QueryRow(fmt.Sprintf(`SELECT status, envelope FROM %s WHERE key = ?`, keyTbl), key).Scan(&status, &envStr)
	if errors.Is(err, sql.ErrNoRows) {
		return Envelope{}, nil, false, nil
	}
	if err != nil {
		return Envelope{}, nil, false, err
	}
	if status == 0 && !includeDeleted {
		return Envelope{}, nil, false, nil
	}
	var env Envelope
	_ = json.Unmarshal([]byte(envStr), &env)
	return env, json.RawMessage(envStr), true, nil
}

// GetKeyVersions devolve o histórico de versões de uma chave + count e hash globais da chave.
func (s *Store) GetKeyVersions(ws, key, after string, limit int, includeEnvelope bool) (count int, hashHex string, items []VersionItem, next *string, err error) {
	if !ValidWorkspace(ws) {
		return 0, "", nil, nil, errors.New("invalid_workspace")
	}
	if limit <= 0 {
		limit = DefaultKeysLimit
	}
	if limit > s.maxKeysLimit {
		limit = s.maxKeysLimit
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		h := sha256.Sum256(nil)
		return 0, hex.EncodeToString(h[:]), []VersionItem{}, nil, nil
	}
	logTbl := fmt.Sprintf("kv_%d_log", id)

	// Hash e count sobre todas as versões da chave no log
	allRows, err := s.db.Query(fmt.Sprintf(`SELECT version FROM %s WHERE key = ? ORDER BY version ASC`, logTbl), key)
	if err != nil {
		return 0, "", nil, nil, err
	}
	hasher := sha256.New()
	for allRows.Next() {
		var ver string
		if err := allRows.Scan(&ver); err != nil {
			allRows.Close()
			return 0, "", nil, nil, err
		}
		count++
		_, _ = hasher.Write([]byte(ver + " " + key + "\n"))
	}
	allRows.Close()
	hashHex = hex.EncodeToString(hasher.Sum(nil))

	var args []any
	where := `WHERE key = ?`
	args = append(args, key)
	if after != "" {
		where += ` AND version > ?`
		args = append(args, after)
	}
	args = append(args, limit+1)
	pRows, err := s.db.Query(fmt.Sprintf(`SELECT version, status, envelope FROM %s %s ORDER BY version ASC LIMIT ?`, logTbl, where), args...)
	if err != nil {
		return 0, "", nil, nil, err
	}
	defer pRows.Close()

	items = make([]VersionItem, 0)
	for pRows.Next() {
		var ver, envStr string
		var st int
		if err := pRows.Scan(&ver, &st, &envStr); err != nil {
			return 0, "", nil, nil, err
		}
		vi := VersionItem{Version: ver, Status: st}
		if includeEnvelope {
			vi.Envelope = json.RawMessage(envStr)
		}
		items = append(items, vi)
	}
	if len(items) > limit {
		items = items[:limit]
		lastVer := items[len(items)-1].Version
		next = &lastVer
	}
	return count, hashHex, items, next, nil
}

// LogQuery define os filtros de GET /v1/ws/{ws}/log.
type LogQuery struct {
	LoUUID          string
	HiUUID          string
	Key             string
	Desc            bool
	After           string
	Limit           int
	IncludeEnvelope bool
}

// ListLog consulta os registros do log por faixa de tempo em ordem de version.
func (s *Store) ListLog(ws string, q LogQuery) ([]LogItem, *string, error) {
	if !ValidWorkspace(ws) {
		return nil, nil, errors.New("invalid_workspace")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultKeysLimit
	}
	if limit > s.maxKeysLimit {
		limit = s.maxKeysLimit
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		return []LogItem{}, nil, nil
	}
	logTbl := fmt.Sprintf("kv_%d_log", id)

	var conds []string
	var args []any
	if q.LoUUID != "" {
		conds = append(conds, `version >= ?`)
		args = append(args, q.LoUUID)
	}
	if q.HiUUID != "" {
		conds = append(conds, `version < ?`)
		args = append(args, q.HiUUID)
	}
	if q.Key != "" {
		conds = append(conds, `key = ?`)
		args = append(args, q.Key)
	}
	if q.After != "" {
		if q.Desc {
			conds = append(conds, `version < ?`)
		} else {
			conds = append(conds, `version > ?`)
		}
		args = append(args, q.After)
	}
	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = "WHERE " + strings.Join(conds, " AND ")
	}
	dir := "ASC"
	if q.Desc {
		dir = "DESC"
	}
	args = append(args, limit+1)
	rows, err := s.db.Query(fmt.Sprintf(`SELECT version, key, status, received_at, envelope FROM %s %s ORDER BY version %s LIMIT ?`, logTbl, whereSQL, dir), args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	items := make([]LogItem, 0)
	for rows.Next() {
		var ver, k, envStr string
		var st int
		var recAt int64
		if err := rows.Scan(&ver, &k, &st, &recAt, &envStr); err != nil {
			return nil, nil, err
		}
		li := LogItem{Version: ver, Key: k, Status: st, ReceivedAt: recAt}
		if q.IncludeEnvelope {
			li.Envelope = json.RawMessage(envStr)
		}
		items = append(items, li)
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		lastVer := items[len(items)-1].Version
		next = &lastVer
	}
	return items, next, nil
}

// ComputeHash calcula SHA-256("<version> <key>\n") em ordem crescente de version (seção 9).
func (s *Store) ComputeHash(ws string, fromSec int64, toSec *int64, loUUID, hiUUID string) (HashResponse, error) {
	if !ValidWorkspace(ws) {
		return HashResponse{}, errors.New("invalid_workspace")
	}
	resp := HashResponse{
		From: fromSec,
		To:   toSec,
	}
	hasher := sha256.New()

	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.wsIDs[ws]
	if !ok {
		resp.Hash = hex.EncodeToString(hasher.Sum(nil))
		return resp, nil
	}
	logTbl := fmt.Sprintf("kv_%d_log", id)

	var conds []string
	var args []any
	if loUUID != "" {
		conds = append(conds, `version >= ?`)
		args = append(args, loUUID)
	}
	if hiUUID != "" {
		conds = append(conds, `version < ?`)
		args = append(args, hiUUID)
	}
	whereSQL := ""
	if len(conds) > 0 {
		whereSQL = "WHERE " + strings.Join(conds, " AND ")
	}

	rows, err := s.db.Query(fmt.Sprintf(`SELECT version, key FROM %s %s ORDER BY version ASC`, logTbl, whereSQL), args...)
	if err != nil {
		return HashResponse{}, err
	}
	defer rows.Close()

	var minV, maxV string
	for rows.Next() {
		var ver, k string
		if err := rows.Scan(&ver, &k); err != nil {
			return HashResponse{}, err
		}
		if resp.Count == 0 {
			minV = ver
		}
		maxV = ver
		resp.Count++
		_, _ = hasher.Write([]byte(ver + " " + k + "\n"))
	}
	if err := rows.Err(); err != nil {
		return HashResponse{}, err
	}
	resp.Hash = hex.EncodeToString(hasher.Sum(nil))
	if resp.Count > 0 {
		resp.MinVersion = &minV
		resp.MaxVersion = &maxV
	}
	return resp, nil
}

// ListPeers lista todos os pares cadastrados na tabela global peers.
func (s *Store) ListPeers(includeToken bool) ([]PeerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT name, scheme, host, port, token, enabled, workspaces FROM peers ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PeerConfig, 0)
	for rows.Next() {
		var p PeerConfig
		var en int
		var wsCSV string
		if err := rows.Scan(&p.Name, &p.Scheme, &p.Host, &p.Port, &p.Token, &en, &wsCSV); err != nil {
			return nil, err
		}
		p.Enabled = en != 0
		if !includeToken {
			p.Token = ""
		}
		if wsCSV == "" {
			p.Workspaces = []string{"*"}
		} else {
			p.Workspaces = strings.Split(wsCSV, ",")
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpsertPeer cadastra ou atualiza um par na tabela global peers.
func (s *Store) UpsertPeer(p PeerConfig) error {
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Host) == "" {
		return errors.New("invalid_peer")
	}
	if p.Scheme == "" {
		p.Scheme = "http"
	}
	if p.Scheme != "http" && p.Scheme != "https" {
		return errors.New("invalid_scheme")
	}
	if p.Port <= 0 || p.Port > 65535 {
		p.Port = DefaultPort
	}
	if len(p.Workspaces) == 0 {
		p.Workspaces = []string{"*"}
	}
	wsCSV := strings.Join(p.Workspaces, ",")
	en := 0
	if p.Enabled {
		en = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
INSERT INTO peers (name, scheme, host, port, token, enabled, workspaces)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(name) DO UPDATE SET
	scheme = excluded.scheme,
	host = excluded.host,
	port = excluded.port,
	token = excluded.token,
	enabled = excluded.enabled,
	workspaces = excluded.workspaces
`, p.Name, p.Scheme, p.Host, p.Port, p.Token, en, wsCSV)
	return err
}

// DeletePeer remove um par da tabela global peers.
func (s *Store) DeletePeer(name string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM peers WHERE name = ?`, name)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
