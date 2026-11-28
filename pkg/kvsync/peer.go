package kvsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/patrickbrandao/go-loghub-uuidv7"
	"github.com/patrickbrandao/railapp/pkg/servers"
)

// PeerStatuses devolve uma cópia do estado em runtime dos pares gerenciados.
func (e *Engine) PeerStatuses() []PeerRuntimeStatus {
	e.peersMu.Lock()
	defer e.peersMu.Unlock()
	out := make([]PeerRuntimeStatus, 0, len(e.peerStatus))
	for _, st := range e.peerStatus {
		out = append(out, st)
	}
	return out
}

// StartPeerLoops inicia os loops de conexão para todos os pares habilitados na tabela peers.
func (e *Engine) StartPeerLoops() error {
	peers, err := e.store.ListPeers(true)
	if err != nil {
		return err
	}
	for _, p := range peers {
		e.syncPeerWorker(p)
	}
	return nil
}

// UpsertAndSyncPeer grava um par no banco e inicia/reinicia seu worker de conexão.
func (e *Engine) UpsertAndSyncPeer(p PeerConfig) error {
	if err := e.store.UpsertPeer(p); err != nil {
		return err
	}
	e.syncPeerWorker(p)
	return nil
}

// RemovePeer remove o par do banco e encerra imediatamente sua conexão ativa.
func (e *Engine) RemovePeer(name string) error {
	_, err := e.store.DeletePeer(name)
	e.peersMu.Lock()
	if cancel, ok := e.peerCancel[name]; ok {
		cancel()
		delete(e.peerCancel, name)
	}
	delete(e.peerStatus, name)
	e.peersMu.Unlock()

	e.sessMu.Lock()
	for _, sess := range e.sessions {
		if sess.peerName == name {
			delete(e.sessions, sess.id)
			if cur, ok := e.byRemoteID[sess.remoteUUID]; ok && cur.id == sess.id {
				delete(e.byRemoteID, sess.remoteUUID)
			}
			go sess.close()
		}
	}
	e.sessMu.Unlock()
	return err
}

func (e *Engine) syncPeerWorker(p PeerConfig) {
	e.peersMu.Lock()
	if prevCancel, ok := e.peerCancel[p.Name]; ok {
		prevCancel()
		delete(e.peerCancel, p.Name)
	}
	if !p.Enabled {
		delete(e.peerStatus, p.Name)
		e.peersMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(e.rootCtx)
	e.peerCancel[p.Name] = cancel
	e.peerStatus[p.Name] = PeerRuntimeStatus{
		Name:     p.Name,
		Endpoint: net.JoinHostPort(p.Host, strconv.Itoa(p.Port)),
	}
	e.peersMu.Unlock()

	go e.runPeerLoop(ctx, p)
}

func (e *Engine) updatePeerStatus(name string, fn func(*PeerRuntimeStatus)) {
	e.peersMu.Lock()
	defer e.peersMu.Unlock()
	st, ok := e.peerStatus[name]
	if !ok {
		return
	}
	fn(&st)
	e.peerStatus[name] = st
}

func candidateEndpoints(p PeerConfig) []servers.Endpoint {
	eps := servers.ResolveEndpoints(p.Host, p.Port)
	if len(eps) > 0 {
		return eps
	}
	return []servers.Endpoint{{Host: p.Host, Port: p.Port}}
}

func (e *Engine) runPeerLoop(ctx context.Context, p PeerConfig) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		var lastErr error
		connectedOnce := false
		for _, ep := range candidateEndpoints(p) {
			if ctx.Err() != nil {
				return
			}
			start := time.Now()
			err := e.connectAndSyncEndpointOnce(ctx, p, ep)
			if ctx.Err() != nil {
				return
			}
			if time.Since(start) > 2*time.Second || err == nil {
				connectedOnce = true
			}
			lastErr = err
			if err == nil {
				break
			}
		}

		if lastErr != nil {
			e.updatePeerStatus(p.Name, func(st *PeerRuntimeStatus) {
				st.Connected = false
				st.LastError = lastErr.Error()
			})
		} else {
			e.updatePeerStatus(p.Name, func(st *PeerRuntimeStatus) {
				st.Connected = false
			})
		}
		if connectedOnce {
			backoff = time.Second
		}

		jitter := time.Duration(rand.IntN(300)) * time.Millisecond
		wait := backoff + jitter
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (e *Engine) connectAndSyncEndpointOnce(ctx context.Context, p PeerConfig, ep servers.Endpoint) error {
	wsScheme := "ws"
	httpScheme := "http"
	if p.Scheme == "https" {
		wsScheme = "wss"
		httpScheme = "https"
	}
	hostPort := ep.HostPort()
	wsURL := fmt.Sprintf("%s://%s/v1/stream", wsScheme, hostPort)
	baseHTTP := fmt.Sprintf("%s://%s", httpScheme, hostPort)

	dialer := websocket.Dialer{
		HandshakeTimeout: 8 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return err
	}
	conn.SetReadLimit(int64(MaxBatchSize)*(MaxEnvelopeBytes+128) + 4096)

	workspaces := p.Workspaces
	if len(workspaces) == 0 {
		workspaces = []string{"*"}
	}
	hello := streamMsg{
		Op:         "hello",
		From:       e.agentUUID,
		Token:      p.Token,
		Workspaces: workspaces,
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteJSON(hello); err != nil {
		_ = conn.Close()
		return err
	}

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var welcome streamMsg
	if err := conn.ReadJSON(&welcome); err != nil {
		_ = conn.Close()
		return err
	}
	if welcome.Op != "welcome" {
		_ = conn.Close()
		return fmt.Errorf("unexpected stream reply op=%q (%s)", welcome.Op, welcome.Message)
	}
	remU, err := uuidv7.FromString(strings.TrimSpace(welcome.From))
	if err != nil || !remU.IsValid() {
		_ = conn.Close()
		return fmt.Errorf("invalid remote AgentUUID in welcome")
	}
	remoteUUID := remU.String()
	if remoteUUID == e.agentUUID {
		_ = conn.Close()
		return fmt.Errorf("connected to self")
	}

	sess := e.registerSession(remoteUUID, p.Name, workspaces, conn)
	defer e.unregisterSession(sess)

	e.updatePeerStatus(p.Name, func(st *PeerRuntimeStatus) {
		st.Connected = true
		st.RemoteUUID = remoteUUID
		st.Endpoint = hostPort
		st.LastError = ""
		st.LastSyncAt = time.Now().UTC().Unix()
	})

	syncCtx, syncCancel := context.WithCancel(ctx)
	defer syncCancel()
	go func() {
		client := &http.Client{Timeout: 15 * time.Second}
		_ = e.reconcileWithPeerHTTP(syncCtx, client, baseHTTP, p.Token, workspaces, sess.id)
		e.updatePeerStatus(p.Name, func(st *PeerRuntimeStatus) {
			st.LastSyncAt = time.Now().UTC().Unix()
		})

		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-syncCtx.Done():
				return
			case <-ticker.C:
				if sess.closed.Load() {
					return
				}
				_ = e.reconcileWithPeerHTTP(syncCtx, client, baseHTTP, p.Token, workspaces, sess.id)
				e.updatePeerStatus(p.Name, func(st *PeerRuntimeStatus) {
					st.LastSyncAt = time.Now().UTC().Unix()
				})
			}
		}
	}()

	go func() {
		<-syncCtx.Done()
		sess.close()
	}()

	e.serveStreamLoop(sess)
	return nil
}

// SyncOnceFromHTTP sincroniza pontualmente chaves vigentes + log completo com um endpoint HTTP (ex.: join inicial).
func (e *Engine) SyncOnceFromHTTP(ctx context.Context, baseHTTP, token, workspace string) error {
	client := &http.Client{Timeout: 15 * time.Second}
	return e.reconcileWorkspaceHTTP(ctx, client, strings.TrimRight(baseHTTP, "/"), token, workspace, "")
}

func (e *Engine) reconcileWithPeerHTTP(ctx context.Context, client *http.Client, baseHTTP, token string, workspaces []string, sourceSessID string) error {
	wsSet := make(map[string]bool)
	subscribeAll := false
	for _, w := range workspaces {
		if w == "*" {
			subscribeAll = true
		} else if ValidWorkspace(w) {
			wsSet[w] = true
		}
	}
	if subscribeAll {
		wsSet["railapp"] = true
		if localWS, err := e.store.ListWorkspaces(); err == nil {
			for _, w := range localWS {
				wsSet[w.Workspace] = true
			}
		}
		if remWS, err := fetchRemoteWorkspaces(ctx, client, baseHTTP, token); err == nil {
			for _, w := range remWS {
				wsSet[w] = true
			}
		}
	}
	for ws := range wsSet {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = e.reconcileWorkspaceHTTP(ctx, client, baseHTTP, token, ws, sourceSessID)
	}
	return nil
}

func fetchRemoteWorkspaces(ctx context.Context, client *http.Client, baseHTTP, token string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseHTTP+"/v1/ws", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var payload struct {
		Items []WorkspaceInfo `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	var out []string
	for _, it := range payload.Items {
		if ValidWorkspace(it.Workspace) {
			out = append(out, it.Workspace)
		}
	}
	return out, nil
}

func (e *Engine) reconcileWorkspaceHTTP(ctx context.Context, client *http.Client, baseHTTP, token, ws, sourceSessID string) error {
	remHash, err := fetchRemoteHash(ctx, client, baseHTTP, token, ws)
	if err != nil {
		return err
	}
	locHash, err := e.store.ComputeHash(ws, 0, nil, "", "")
	if err == nil && locHash.Hash == remHash.Hash && locHash.Count == remHash.Count {
		return nil
	}

	if remHash.Count > 0 {
		after := ""
		for {
			u := fmt.Sprintf("%s/v1/ws/%s/keys?deleted=1&limit=500", baseHTTP, url.PathEscape(ws))
			if after != "" {
				u += "&after=" + url.QueryEscape(after)
			}
			req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if rErr != nil {
				break
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, rErr := client.Do(req)
			if rErr != nil {
				return rErr
			}
			var page struct {
				Items []KeyItem `json:"items"`
				Next  *string   `json:"next"`
			}
			decErr := json.NewDecoder(resp.Body).Decode(&page)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || decErr != nil {
				break
			}
			for _, it := range page.Items {
				if len(it.Envelope) > 0 {
					e.ingestRawAndBroadcast(it.Envelope, ws, sourceSessID)
				}
			}
			if page.Next == nil || *page.Next == "" {
				break
			}
			after = *page.Next
		}
	}

	locHash, _ = e.store.ComputeHash(ws, 0, nil, "", "")
	if remHash.Count > 0 && locHash.Hash != remHash.Hash {
		after := ""
		for {
			u := fmt.Sprintf("%s/v1/ws/%s/log?limit=500", baseHTTP, url.PathEscape(ws))
			if after != "" {
				u += "&after=" + url.QueryEscape(after)
			}
			req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if rErr != nil {
				break
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, rErr := client.Do(req)
			if rErr != nil {
				return rErr
			}
			var page struct {
				Items []LogItem `json:"items"`
				Next  *string   `json:"next"`
			}
			decErr := json.NewDecoder(resp.Body).Decode(&page)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || decErr != nil {
				break
			}
			for _, it := range page.Items {
				if len(it.Envelope) > 0 {
					e.ingestRawAndBroadcast(it.Envelope, ws, sourceSessID)
				}
			}
			if page.Next == nil || *page.Next == "" {
				break
			}
			after = *page.Next
		}
	}

	remHashAfter, err := fetchRemoteHash(ctx, client, baseHTTP, token, ws)
	locHashAfter, _ := e.store.ComputeHash(ws, 0, nil, "", "")
	if err == nil && locHashAfter.Count > 0 && locHashAfter.Hash != remHashAfter.Hash {
		after := ""
		for {
			items, next, lErr := e.store.ListLog(ws, LogQuery{
				After:           after,
				Limit:           MaxBatchSize,
				IncludeEnvelope: true,
			})
			if lErr != nil || len(items) == 0 {
				break
			}
			var batch []Envelope
			for _, li := range items {
				var env Envelope
				if json.Unmarshal(li.Envelope, &env) == nil {
					if relayed, ok := RelayCopy(env, e.agentUUID); ok {
						batch = append(batch, relayed)
					}
				}
			}
			if len(batch) > 0 {
				bodyBytes, _ := json.Marshal(map[string]any{"envelopes": batch})
				req, pErr := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/v1/ws/%s/log", baseHTTP, url.PathEscape(ws)), bytes.NewReader(bodyBytes))
				if pErr == nil {
					req.Header.Set("Content-Type", "application/json")
					if token != "" {
						req.Header.Set("Authorization", "Bearer "+token)
					}
					if resp, doErr := client.Do(req); doErr == nil {
						_, _ = io.Copy(io.Discard, resp.Body)
						resp.Body.Close()
					}
				}
			}
			if next == nil || *next == "" {
				break
			}
			after = *next
		}
	}

	return nil
}

func fetchRemoteHash(ctx context.Context, client *http.Client, baseHTTP, token, ws string) (HashResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v1/ws/%s/hash", baseHTTP, url.PathEscape(ws)), nil)
	if err != nil {
		return HashResponse{}, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return HashResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HashResponse{}, fmt.Errorf("remote hash status %d", resp.StatusCode)
	}
	var hr HashResponse
	if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
		return HashResponse{}, err
	}
	return hr, nil
}
