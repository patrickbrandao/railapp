package kvsync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/patrickbrandao/go-loghub-uuidv7"
)

type streamMsg struct {
	Op         string            `json:"op"`
	From       string            `json:"from,omitempty"`
	Token      string            `json:"token,omitempty"`
	Workspaces []string          `json:"workspaces,omitempty"`
	Envelope   json.RawMessage   `json:"envelope,omitempty"`
	Envelopes  []json.RawMessage `json:"envelopes,omitempty"`
	UUID       string            `json:"uuid,omitempty"`
	Result     string            `json:"result,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Error      string            `json:"error,omitempty"`
	Message    string            `json:"message,omitempty"`
}

type wsSession struct {
	id         string
	peerName   string
	remoteUUID string
	workspaces map[string]bool
	conn       *websocket.Conn
	writeMu    sync.Mutex
	closed     atomic.Bool
}

func (sess *wsSession) subscribes(ws string) bool {
	return sess.workspaces["*"] || sess.workspaces[ws]
}

func (sess *wsSession) writeJSON(v any) error {
	if sess.closed.Load() {
		return io.EOF
	}
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	_ = sess.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return sess.conn.WriteJSON(v)
}

func (sess *wsSession) close() {
	if sess.closed.CompareAndSwap(false, true) {
		_ = sess.conn.Close()
	}
}

// Engine reúne o Store SQLite, o servidor HTTP/WebSocket (/v1/...) e o sincronizador de pares.
type Engine struct {
	store     *Store
	agentUUID string
	authToken string
	upgrader  websocket.Upgrader

	sessMu     sync.RWMutex
	sessions   map[string]*wsSession // sessionID -> session
	byRemoteID map[string]*wsSession // remote AgentUUID -> active session
	seqCounter atomic.Uint64

	peersMu    sync.Mutex
	peerCancel map[string]context.CancelFunc
	peerStatus map[string]PeerRuntimeStatus
	rootCtx    context.Context
	rootCancel context.CancelFunc
}

// PeerRuntimeStatus informa o estado atual da conexão com um par cadastrado.
type PeerRuntimeStatus struct {
	Name       string `json:"name"`
	Connected  bool   `json:"connected"`
	RemoteUUID string `json:"remote_uuid"`
	Endpoint   string `json:"endpoint"`
	LastSyncAt int64  `json:"last_sync_at"`
	LastError  string `json:"last_error"`
}

// NewEngine instancia um novo motor kvsync.
func NewEngine(store *Store, agentUUID string, authToken string) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{
		store:     store,
		agentUUID: strings.ToLower(strings.TrimSpace(agentUUID)),
		authToken: authToken,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  65536,
			WriteBufferSize: 65536,
			CheckOrigin:     func(r *http.Request) bool { return true },
		},
		sessions:   make(map[string]*wsSession),
		byRemoteID: make(map[string]*wsSession),
		peerCancel: make(map[string]context.CancelFunc),
		peerStatus: make(map[string]PeerRuntimeStatus),
		rootCtx:    ctx,
		rootCancel: cancel,
	}
}

// Store devolve a instância subjacente de Store.
func (e *Engine) Store() *Store {
	return e.store
}

// AgentUUID devolve o AgentUUID local do servidor kvsync.
func (e *Engine) AgentUUID() string {
	return e.agentUUID
}

// Close encerra todas as conexões ativas de stream e loops de pares.
func (e *Engine) Close() {
	e.rootCancel()
	e.peersMu.Lock()
	for _, cancel := range e.peerCancel {
		cancel()
	}
	e.peerCancel = make(map[string]context.CancelFunc)
	e.peersMu.Unlock()

	e.sessMu.Lock()
	for _, sess := range e.sessions {
		sess.close()
	}
	e.sessions = make(map[string]*wsSession)
	e.byRemoteID = make(map[string]*wsSession)
	e.sessMu.Unlock()
}

// PutLocal cria, grava e propaga uma nova versão de chave originada localmente (step=0).
func (e *Engine) PutLocal(workspace, key, envType string, status int, sid int64, value any) (Envelope, IngestOutcome, error) {
	env, err := NewOriginEnvelope(e.agentUUID, workspace, key, envType, status, sid, value)
	if err != nil {
		return Envelope{}, IngestOutcome{}, err
	}
	ts, _ := uuidv7.MustParse(env.UUID).Timestamp()
	out := e.ingestAndBroadcast(env, ts.Unix(), "")
	return env, out, nil
}

// DeleteLocal cria uma versão deletada (status=0, value={}) originada localmente.
func (e *Engine) DeleteLocal(workspace, key, envType string) (Envelope, IngestOutcome, error) {
	return e.PutLocal(workspace, key, envType, 0, 0, json.RawMessage(`{}`))
}

func (e *Engine) ingestRawAndBroadcast(raw []byte, expectedWS, sourceSessionID string) IngestOutcome {
	out := e.store.IngestRaw(raw, expectedWS)
	if out.Result == ResultInserted {
		e.broadcastEnvelope(out.Envelope, sourceSessionID)
	}
	return out
}

func (e *Engine) ingestAndBroadcast(env Envelope, tsSec int64, sourceSessionID string) IngestOutcome {
	out := e.store.IngestEnvelope(env, tsSec)
	if out.Result == ResultInserted {
		e.broadcastEnvelope(out.Envelope, sourceSessionID)
	}
	return out
}

func (e *Engine) broadcastEnvelope(env Envelope, excludeSessionID string) {
	relayed, ok := RelayCopy(env, e.agentUUID)
	if !ok {
		return
	}
	raw, err := json.Marshal(relayed)
	if err != nil {
		return
	}
	msg := streamMsg{
		Op:       "record",
		Envelope: raw,
	}

	e.sessMu.RLock()
	targets := make([]*wsSession, 0, len(e.sessions))
	for id, sess := range e.sessions {
		if id == excludeSessionID {
			continue
		}
		if sess.subscribes(env.Space) {
			targets = append(targets, sess)
		}
	}
	e.sessMu.RUnlock()

	for _, sess := range targets {
		if err := sess.writeJSON(msg); err != nil {
			e.unregisterSession(sess)
		}
	}
}

func (e *Engine) registerSession(remoteUUID, peerName string, workspaces []string, conn *websocket.Conn) *wsSession {
	wsMap := make(map[string]bool)
	if len(workspaces) == 0 {
		wsMap["*"] = true
	} else {
		for _, w := range workspaces {
			wsMap[w] = true
		}
	}
	id := fmt.Sprintf("sess-%d", e.seqCounter.Add(1))
	sess := &wsSession{
		id:         id,
		peerName:   peerName,
		remoteUUID: remoteUUID,
		workspaces: wsMap,
		conn:       conn,
	}

	e.sessMu.Lock()
	if prev, dup := e.byRemoteID[remoteUUID]; dup {
		delete(e.sessions, prev.id)
		go prev.close()
	}
	e.sessions[id] = sess
	e.byRemoteID[remoteUUID] = sess
	e.sessMu.Unlock()
	return sess
}

func (e *Engine) unregisterSession(sess *wsSession) {
	if sess == nil {
		return
	}
	sess.close()
	e.sessMu.Lock()
	delete(e.sessions, sess.id)
	if cur, ok := e.byRemoteID[sess.remoteUUID]; ok && cur.id == sess.id {
		delete(e.byRemoteID, sess.remoteUUID)
	}
	e.sessMu.Unlock()
}

// ActiveStreamCount devolve a quantidade de sessões WebSocket ativas no momento.
func (e *Engine) ActiveStreamCount() int {
	e.sessMu.RLock()
	defer e.sessMu.RUnlock()
	return len(e.sessions)
}

// Handler retorna o http.Handler com todas as rotas /v1 do kvsync.
func (e *Engine) Handler() http.Handler {
	return http.HandlerFunc(e.serveHTTP)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	writeJSON(w, code, map[string]string{
		"error":   errCode,
		"message": msg,
	})
}

func (e *Engine) checkHTTPAuth(w http.ResponseWriter, r *http.Request) bool {
	if e.authToken == "" {
		return true
	}
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if hdr == "Bearer "+e.authToken {
		return true
	}
	writeErr(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
	return false
}

func (e *Engine) serveHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.EscapedPath()
	if rawPath == "" {
		rawPath = r.URL.Path
	}

	if rawPath == "/v1/stream" && r.Method == http.MethodGet {
		e.handleStreamInbound(w, r)
		return
	}

	if !e.checkHTTPAuth(w, r) {
		return
	}

	if rawPath == "/v1/peers" && r.Method == http.MethodGet {
		peers, err := e.store.ListPeers(false)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":   peers,
			"runtime": e.PeerStatuses(),
		})
		return
	}

	if strings.HasPrefix(rawPath, "/v1/peers/") {
		nameEnc := strings.TrimPrefix(rawPath, "/v1/peers/")
		name, err := url.PathUnescape(nameEnc)
		if err != nil || name == "" || strings.Contains(name, "/") {
			writeErr(w, http.StatusBadRequest, "invalid_peer_name", "invalid peer name")
			return
		}
		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(io.LimitReader(r.Body, 65536))
			if err != nil {
				writeErr(w, http.StatusBadRequest, "read_error", err.Error())
				return
			}
			p := PeerConfig{
				Name:       name,
				Scheme:     "http",
				Port:       DefaultPort,
				Enabled:    true,
				Workspaces: []string{"*"},
			}
			if len(strings.TrimSpace(string(body))) > 0 {
				if err := json.Unmarshal(body, &p); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid_json", err.Error())
					return
				}
			}
			p.Name = name
			if err := e.UpsertAndSyncPeer(p); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid_peer", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"name": p.Name, "result": "updated"})
		case http.MethodDelete:
			if err := e.RemovePeer(name); err != nil {
				writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"name": name, "result": "deleted"})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
		return
	}

	if rawPath == "/v1/ws" && r.Method == http.MethodGet {
		items, err := e.store.ListWorkspaces()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}

	if !strings.HasPrefix(rawPath, "/v1/ws/") {
		writeErr(w, http.StatusNotFound, "not_found", "route not found")
		return
	}

	rest := strings.TrimPrefix(rawPath, "/v1/ws/")
	wsEnc := rest
	subPath := ""
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		wsEnc = rest[:slash]
		subPath = rest[slash+1:]
	}
	ws, err := url.PathUnescape(wsEnc)
	if err != nil || !ValidWorkspace(ws) {
		writeErr(w, http.StatusBadRequest, "invalid_workspace", "invalid workspace name")
		return
	}

	if subPath == "" {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		info, err := e.store.GetWorkspace(ws)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, info)
		return
	}

	if subPath == "keys" && r.Method == http.MethodGet {
		e.handleListKeys(w, r, ws)
		return
	}
	if strings.HasPrefix(subPath, "keys/") {
		keyRaw := strings.TrimPrefix(subPath, "keys/")
		key, err := url.PathUnescape(keyRaw)
		if err != nil || !ValidKey(key) {
			writeErr(w, http.StatusBadRequest, "invalid_key", "invalid key")
			return
		}
		switch r.Method {
		case http.MethodGet:
			incDel := r.URL.Query().Get("deleted") == "1"
			_, rawEnv, ok, err := e.store.GetKey(ws, key, incDel)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
				return
			}
			if !ok {
				writeErr(w, http.StatusNotFound, "not_found", "key not found")
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(rawEnv)
			_, _ = w.Write([]byte("\n"))
		case http.MethodPut:
			e.handlePutKey(w, r, ws, key)
		case http.MethodDelete:
			env, out, err := e.DeleteLocal(ws, key, "kvsync")
			if err != nil {
				writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			if out.Result == ResultRefused || out.Result == ResultInvalid {
				writeErr(w, http.StatusBadRequest, string(out.Result), out.Reason)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": env.UUID, "result": out.Result})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
		return
	}

	if strings.HasPrefix(subPath, "versions/") && r.Method == http.MethodGet {
		keyRaw := strings.TrimPrefix(subPath, "versions/")
		key, err := url.PathUnescape(keyRaw)
		if err != nil || !ValidKey(key) {
			writeErr(w, http.StatusBadRequest, "invalid_key", "invalid key")
			return
		}
		q := r.URL.Query()
		limit := DefaultKeysLimit
		if lStr := q.Get("limit"); lStr != "" {
			if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
				limit = n
			}
		}
		incEnv := q.Get("envelope") == "1"
		count, hashHex, items, next, err := e.store.GetKeyVersions(ws, key, q.Get("after"), limit, incEnv)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"key":   key,
			"count": count,
			"hash":  hashHex,
			"items": items,
			"next":  next,
		})
		return
	}

	if subPath == "log" {
		switch r.Method {
		case http.MethodGet:
			e.handleGetLog(w, r, ws)
		case http.MethodPost:
			e.handlePostLog(w, r, ws)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
		}
		return
	}

	if subPath == "hash" && r.Method == http.MethodGet {
		q := r.URL.Query()
		fromSec, toSec, loUUID, hiUUID, err := ResolveTimeRange(q.Get("from"), q.Get("to"), q.Get("last"), time.Now().UTC())
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_time_range", err.Error())
			return
		}
		res, err := e.store.ComputeHash(ws, fromSec, toSec, loUUID, hiUUID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	writeErr(w, http.StatusNotFound, "not_found", "route not found")
}

func (e *Engine) handleListKeys(w http.ResponseWriter, r *http.Request, ws string) {
	q := r.URL.Query()
	kq := KeysQuery{
		Prefix:          q.Get("prefix"),
		IncludeDeleted:  q.Get("deleted") == "1",
		OrderByVersion:  q.Get("order") == "version",
		Desc:            q.Get("desc") == "1",
		After:           q.Get("after"),
		Limit:           DefaultKeysLimit,
		IncludeEnvelope: q.Get("envelope") != "0",
	}
	if q.Get("order") != "" && q.Get("order") != "key" && q.Get("order") != "version" {
		writeErr(w, http.StatusBadRequest, "invalid_order", "order must be key or version")
		return
	}
	if stStr := q.Get("status"); stStr != "" {
		st, err := strconv.Atoi(stStr)
		if err != nil || st < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_status", "status must be integer >= 0")
			return
		}
		kq.StatusFilter = &st
	}
	if limStr := q.Get("limit"); limStr != "" {
		n, err := strconv.Atoi(limStr)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_limit", "limit must be integer >= 0")
			return
		}
		kq.Limit = n
	}
	items, next, err := e.store.ListKeys(ws, kq)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"next":  next,
	})
}

func (e *Engine) handlePutKey(w http.ResponseWriter, r *http.Request, ws, key string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxEnvelopeBytes+4096))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_error", err.Error())
		return
	}
	req := struct {
		Status *int            `json:"status"`
		Value  json.RawMessage `json:"value"`
		Type   string          `json:"type"`
		SID    int64           `json:"sid"`
	}{
		Type: "kvsync",
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	if len(strings.TrimSpace(string(req.Value))) == 0 {
		req.Value = json.RawMessage(`{}`)
	}
	if req.Type == "" {
		req.Type = "kvsync"
	}
	env, out, err := e.PutLocal(ws, key, req.Type, status, req.SID, req.Value)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if out.Result == ResultRefused || out.Result == ResultInvalid {
		writeErr(w, http.StatusBadRequest, string(out.Result), out.Reason)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": env.UUID,
		"result":  out.Result,
	})
}

func (e *Engine) handleGetLog(w http.ResponseWriter, r *http.Request, ws string) {
	q := r.URL.Query()
	var loUUID, hiUUID string
	if q.Get("from") != "" || q.Get("to") != "" || q.Get("last") != "" {
		var err error
		_, _, loUUID, hiUUID, err = ResolveTimeRange(q.Get("from"), q.Get("to"), q.Get("last"), time.Now().UTC())
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_time_range", err.Error())
			return
		}
	}
	limit := DefaultKeysLimit
	if limStr := q.Get("limit"); limStr != "" {
		n, err := strconv.Atoi(limStr)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "invalid_limit", "invalid limit")
			return
		}
		if n == 0 {
			limit = MaxKeysLimit
		} else {
			limit = n
		}
	}
	items, next, err := e.store.ListLog(ws, LogQuery{
		LoUUID:          loUUID,
		HiUUID:          hiUUID,
		Key:             q.Get("key"),
		Desc:            q.Get("desc") == "1",
		After:           q.Get("after"),
		Limit:           limit,
		IncludeEnvelope: q.Get("envelope") != "0",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"next":  next,
	})
}

func (e *Engine) handlePostLog(w http.ResponseWriter, r *http.Request, ws string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(MaxBatchSize)*(MaxEnvelopeBytes+256)))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_error", err.Error())
		return
	}
	var batch struct {
		Envelopes []json.RawMessage `json:"envelopes"`
	}
	if err := json.Unmarshal(body, &batch); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if len(batch.Envelopes) > MaxBatchSize {
		writeErr(w, http.StatusBadRequest, "batch_too_large", fmt.Sprintf("max %d envelopes per request", MaxBatchSize))
		return
	}
	results := make([]IngestOutcome, len(batch.Envelopes))
	for i, raw := range batch.Envelopes {
		results[i] = e.ingestRawAndBroadcast(raw, ws, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (e *Engine) handleStreamInbound(w http.ResponseWriter, r *http.Request) {
	conn, err := e.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(int64(MaxBatchSize)*(MaxEnvelopeBytes+128) + 4096)

	// Primeiro frame deve ser hello em até 10s
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hello streamMsg
	if err := conn.ReadJSON(&hello); err != nil {
		_ = conn.WriteJSON(streamMsg{Op: "error", Error: "invalid_hello", Message: "expected hello JSON frame"})
		_ = conn.Close()
		return
	}
	if hello.Op != "hello" {
		_ = conn.WriteJSON(streamMsg{Op: "error", Error: "expected_hello", Message: "first frame must be op=hello"})
		_ = conn.Close()
		return
	}
	if e.authToken != "" && hello.Token != e.authToken {
		_ = conn.WriteJSON(streamMsg{Op: "error", Error: "unauthorized", Message: "invalid token"})
		_ = conn.Close()
		return
	}
	remU, err := uuidv7.FromString(strings.TrimSpace(hello.From))
	if err != nil || !remU.IsValid() {
		_ = conn.WriteJSON(streamMsg{Op: "error", Error: "invalid_from", Message: "from must be a valid UUIDv7"})
		_ = conn.Close()
		return
	}
	remoteUUID := remU.String()
	if remoteUUID == e.agentUUID {
		_ = conn.WriteJSON(streamMsg{Op: "error", Error: "self_connection", Message: "cannot connect to self"})
		_ = conn.Close()
		return
	}

	sess := e.registerSession(remoteUUID, "", hello.Workspaces, conn)
	defer e.unregisterSession(sess)

	welcome := streamMsg{
		Op:         "welcome",
		From:       e.agentUUID,
		Workspaces: []string{"*"},
	}
	if err := sess.writeJSON(welcome); err != nil {
		return
	}

	e.serveStreamLoop(sess)
}

func (e *Engine) serveStreamLoop(sess *wsSession) {
	sess.conn.SetPongHandler(func(string) error {
		_ = sess.conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})
	_ = sess.conn.SetReadDeadline(time.Now().Add(60 * time.Second))

	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-e.rootCtx.Done():
				sess.close()
				return
			case <-ticker.C:
				if sess.closed.Load() {
					return
				}
				sess.writeMu.Lock()
				_ = sess.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := sess.conn.WriteMessage(websocket.PingMessage, nil)
				sess.writeMu.Unlock()
				if err != nil {
					sess.close()
					return
				}
			}
		}
	}()

	for {
		var msg streamMsg
		if err := sess.conn.ReadJSON(&msg); err != nil {
			return
		}
		_ = sess.conn.SetReadDeadline(time.Now().Add(60 * time.Second))

		switch msg.Op {
		case "record":
			if len(msg.Envelope) == 0 {
				continue
			}
			out := e.ingestRawAndBroadcast(msg.Envelope, "", sess.id)
			if out.Result == ResultRefused || out.Result == ResultInvalid {
				uid := ""
				if out.UUID != nil {
					uid = *out.UUID
				}
				_ = sess.writeJSON(streamMsg{
					Op:     "result",
					UUID:   uid,
					Result: string(out.Result),
					Reason: out.Reason,
				})
			}
		case "records":
			if len(msg.Envelopes) > MaxBatchSize {
				_ = sess.writeJSON(streamMsg{
					Op:      "error",
					Error:   "batch_too_large",
					Message: fmt.Sprintf("max %d envelopes per records frame", MaxBatchSize),
				})
				return
			}
			for _, raw := range msg.Envelopes {
				out := e.ingestRawAndBroadcast(raw, "", sess.id)
				if out.Result == ResultRefused || out.Result == ResultInvalid {
					uid := ""
					if out.UUID != nil {
						uid = *out.UUID
					}
					_ = sess.writeJSON(streamMsg{
						Op:     "result",
						UUID:   uid,
						Result: string(out.Result),
						Reason: out.Reason,
					})
				}
			}
		case "result":
			// Opcional informativo
		case "error":
			return
		default:
			_ = sess.writeJSON(streamMsg{
				Op:      "error",
				Error:   "unknown_op",
				Message: fmt.Sprintf("unsupported op %q", msg.Op),
			})
			return
		}
	}
}
