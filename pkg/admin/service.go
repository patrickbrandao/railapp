package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/patrickbrandao/go-loghub-uuidv7"
	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvmesh"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/ospf"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

// Config parametriza o serviço de administração RailApp.
type Config struct {
	KVSyncAPI   string // padrão http://127.0.0.1:48100
	KVSyncToken string
	Workspace   string // padrão railapp
	AgentUUID   string
	Logf        func(format string, args ...any)
}

func (c *Config) setDefaults() {
	if strings.TrimSpace(c.KVSyncAPI) == "" {
		c.KVSyncAPI = "http://127.0.0.1:48100"
	}
	c.KVSyncAPI = strings.TrimRight(c.KVSyncAPI, "/")
	if strings.TrimSpace(c.Workspace) == "" {
		c.Workspace = kvmesh.DefaultWorkspace
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
}

// HostMetrics resume métricas do host Linux reportadas pelo endpoint /v1/railapp/telemetry.
type HostMetrics struct {
	OS         string  `json:"os"`
	Arch       string  `json:"arch"`
	NumCPU     int     `json:"num_cpu"`
	UptimeSec  int64   `json:"uptime_sec"`
	Load1      float64 `json:"load1"`
	Load5      float64 `json:"load5"`
	Load15     float64 `json:"load15"`
	MemTotalMB int64   `json:"mem_total_mb"`
	MemAvailMB int64   `json:"mem_avail_mb"`
}

// NodeTelemetry representa o snapshot de runtime coletado de um nó via /v1/railapp/telemetry.
type NodeTelemetry struct {
	SRVID              string                     `json:"srvid"`
	Reachable          bool                       `json:"reachable"`
	Endpoint           string                     `json:"endpoint"`
	Error              string                     `json:"error"`
	CollectedAt        string                     `json:"collected_at"`
	AgentUUID          string                     `json:"agent_uuid"`
	LocalServer        servers.Server             `json:"local_server"`
	Services           map[string]string          `json:"services"`
	OSPFConfig         ospf.Config                `json:"ospf_config"`
	OSPFStateAvailable bool                       `json:"ospf_state_available"`
	OSPFState          ospf.RuntimeState          `json:"ospf_state"`
	Workspace          kvsync.WorkspaceInfo       `json:"workspace"`
	Hash               kvsync.HashResponse        `json:"hash"`
	ActiveStreams      int                        `json:"active_streams"`
	PeersRuntime       []kvsync.PeerRuntimeStatus `json:"peers_runtime"`
	Host               HostMetrics                `json:"host"`
}

// ServerView agrega o cadastro do servidor no kvsync com sua telemetria de runtime e contadores.
type ServerView struct {
	Server       servers.Server `json:"server"`
	Telemetry    NodeTelemetry  `json:"telemetry"`
	OSPFConfig   ospf.Config    `json:"ospf_config"`
	VLinksCount  int            `json:"vlinks_count"`
	TunnelsCount int            `json:"tunnels_count"`
	Online       bool           `json:"online"`
}

// VLinkItem representa um vlink associado a um servidor.
type VLinkItem struct {
	SRVID      string       `json:"srvid"`
	ServerName string       `json:"server_name"`
	Key        string       `json:"key"`
	VLink      vlinks.VLink `json:"vlink"`
}

// TunnelView agrega o manifesto do túnel com métricas OSPF em tempo real de ambas as pontas.
type TunnelView struct {
	Tunnel   tunnels.Tunnel `json:"tunnel"`
	AName    string         `json:"a_name"`
	BName    string         `json:"b_name"`
	CostAB   int            `json:"cost_ab"`
	CostBA   int            `json:"cost_ba"`
	RTTMinMS float64        `json:"rtt_min_ms"`
	TxABMS   float64        `json:"tx_ab_ms"`
	TxBAMS   float64        `json:"tx_ba_ms"`
	ModeA    string         `json:"mode_a"`
	ModeB    string         `json:"mode_b"`
	FailsA   int            `json:"fails_a"`
	FailsB   int            `json:"fails_b"`
}

// EventRecord representa um evento decodificado do log do kvsync.
type EventRecord struct {
	Version   string          `json:"version"`
	Key       string          `json:"key"`
	Status    int             `json:"status"`
	Type      string          `json:"type"`
	From      string          `json:"from"`
	Step      int             `json:"step"`
	SID       int64           `json:"sid"`
	Space     string          `json:"space"`
	Timestamp string          `json:"timestamp"`
	Value     json.RawMessage `json:"value"`
	Envelope  json.RawMessage `json:"envelope,omitempty"`
}

// CommandRecord combina o pedido (commands/*) com seu resultado (command_results/*).
type CommandRecord struct {
	Command kvmesh.RemoteCommand        `json:"command"`
	Result  *kvmesh.RemoteCommandResult `json:"result,omitempty"`
	Pending bool                        `json:"pending"`
}

// OverviewResponse consolida o painel inicial da interface AdminConsole e do comando `overview`.
type OverviewResponse struct {
	CollectedAt   string               `json:"collected_at"`
	LocalServer   servers.Server       `json:"local_server"`
	Workspace     kvsync.WorkspaceInfo `json:"workspace"`
	Hash          kvsync.HashResponse  `json:"hash"`
	ActiveStreams int                  `json:"active_streams"`
	ServersTotal  int                  `json:"servers_total"`
	ServersOnline int                  `json:"servers_online"`
	VLinksTotal   int                  `json:"vlinks_total"`
	TunnelsTotal  int                  `json:"tunnels_total"`
	TunnelsActive int                  `json:"tunnels_active"`
	AvgLatencyMS  float64              `json:"avg_latency_ms"`
	RecentEvents  []EventRecord        `json:"recent_events"`
	Servers       []ServerView         `json:"servers"`
}

// Service coordena consultas, stream ao vivo e controle remoto sobre a malha RailApp.
type Service struct {
	cfg        Config
	httpClient *http.Client
	telClient  *http.Client

	telMu       sync.RWMutex
	telCache    map[string]NodeTelemetry
	telCachedAt time.Time

	subMu sync.RWMutex
	subs  map[chan EventRecord]struct{}
}

// NewService instancia o motor administrativo.
func NewService(cfg Config) *Service {
	cfg.setDefaults()
	return &Service{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 12 * time.Second},
		telClient:  &http.Client{Timeout: 2500 * time.Millisecond},
		telCache:   make(map[string]NodeTelemetry),
		subs:       make(map[chan EventRecord]struct{}),
	}
}

// Subscribe registra um canal para receber eventos kvsync em tempo real.
func (s *Service) Subscribe() (chan EventRecord, func()) {
	ch := make(chan EventRecord, 64)
	s.subMu.Lock()
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()
	cancel := func() {
		s.subMu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.subMu.Unlock()
	}
	return ch, cancel
}

func (s *Service) publishEvent(ev EventRecord) {
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// RunEventStream mantém uma conexão WebSocket persistente com /v1/stream do kvsync local
// e distribui todos os novos eventos recebidos aos assinantes (UI Web e CLI --follow).
func (s *Service) RunEventStream(ctx context.Context) {
	wsURL := strings.Replace(s.cfg.KVSyncAPI, "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1) + "/v1/stream"

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.consumeStreamOnce(ctx, wsURL)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.cfg.Logf("kvsync stream disconnected: %v (retrying in %s)", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 10*time.Second {
			backoff *= 2
		}
	}
}

func (s *Service) consumeStreamOnce(ctx context.Context, wsURL string) error {
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	hello := map[string]any{
		"op":         "hello",
		"from":       s.cfg.AgentUUID,
		"token":      s.cfg.KVSyncToken,
		"workspaces": []string{s.cfg.Workspace},
	}
	if err := conn.WriteJSON(hello); err != nil {
		return err
	}

	for {
		_, msgBytes, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var msg struct {
			Op        string            `json:"op"`
			Envelope  json.RawMessage   `json:"envelope"`
			Envelopes []json.RawMessage `json:"envelopes"`
		}
		if json.Unmarshal(msgBytes, &msg) != nil {
			continue
		}
		if msg.Op == "record" && len(msg.Envelope) > 0 {
			if ev, ok := decodeEnvelopeEvent(msg.Envelope, true); ok {
				s.publishEvent(ev)
			}
		} else if msg.Op == "batch" {
			for _, raw := range msg.Envelopes {
				if ev, ok := decodeEnvelopeEvent(raw, true); ok {
					s.publishEvent(ev)
				}
			}
		}
	}
}

func (s *Service) doKVRequest(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.KVSyncAPI+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.cfg.KVSyncToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.KVSyncToken)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	return out, resp.StatusCode, err
}

func (s *Service) wsPath(sub string) string {
	return "/v1/ws/" + url.PathEscape(s.cfg.Workspace) + sub
}

// ListKeys consulta chaves no workspace do kvsync.
func (s *Service) ListKeys(ctx context.Context, prefix string, includeDeleted bool) ([]kvsync.KeyItem, error) {
	q := url.Values{}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if includeDeleted {
		q.Set("deleted", "1")
	}
	q.Set("limit", "1000")
	q.Set("envelope", "1")
	raw, code, err := s.doKVRequest(ctx, http.MethodGet, s.wsPath("/keys")+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("kvsync GET /keys status %d: %s", code, strings.TrimSpace(string(raw)))
	}
	var resp struct {
		Items []kvsync.KeyItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// GetKey lê uma chave específica do kvsync.
func (s *Service) GetKey(ctx context.Context, key string, includeDeleted bool) (kvsync.Envelope, bool, error) {
	p := s.wsPath("/keys/") + url.PathEscape(key)
	if includeDeleted {
		p += "?deleted=1"
	}
	raw, code, err := s.doKVRequest(ctx, http.MethodGet, p, nil)
	if err != nil {
		return kvsync.Envelope{}, false, err
	}
	if code == http.StatusNotFound {
		return kvsync.Envelope{}, false, nil
	}
	if code != http.StatusOK {
		return kvsync.Envelope{}, false, fmt.Errorf("kvsync GET key %q status %d: %s", key, code, strings.TrimSpace(string(raw)))
	}
	var env kvsync.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return kvsync.Envelope{}, false, err
	}
	return env, true, nil
}

// PutKey grava uma chave no kvsync, propagando automaticamente para toda a malha.
func (s *Service) PutKey(ctx context.Context, key, envType string, status int, value any) (string, error) {
	if envType == "" {
		envType = "kvsync"
	}
	valBytes, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	reqBody := map[string]any{
		"status": status,
		"type":   envType,
		"value":  json.RawMessage(valBytes),
	}
	raw, code, err := s.doKVRequest(ctx, http.MethodPut, s.wsPath("/keys/")+url.PathEscape(key), reqBody)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("kvsync PUT %q status %d: %s", key, code, strings.TrimSpace(string(raw)))
	}
	var resp struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(raw, &resp)
	return resp.Version, nil
}

// DeleteKey marca uma chave como deletada (status=0) no kvsync.
func (s *Service) DeleteKey(ctx context.Context, key string) (string, error) {
	raw, code, err := s.doKVRequest(ctx, http.MethodDelete, s.wsPath("/keys/")+url.PathEscape(key), nil)
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("kvsync DELETE %q status %d: %s", key, code, strings.TrimSpace(string(raw)))
	}
	var resp struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(raw, &resp)
	return resp.Version, nil
}

// loadAllServers carrega todas as chaves servers/* ativas.
func (s *Service) loadAllServers(ctx context.Context) (map[string]servers.Server, error) {
	items, err := s.ListKeys(ctx, "servers/", false)
	if err != nil {
		return nil, err
	}
	out := make(map[string]servers.Server, len(items))
	for _, it := range items {
		srvid := strings.TrimPrefix(it.Key, "servers/")
		if !servers.ValidSRVID(srvid) {
			continue
		}
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		var srv servers.Server
		if json.Unmarshal(env.Payload.Value, &srv) != nil {
			continue
		}
		srv.SRVID = srvid
		if id, ok := servers.ParseSRVID(srvid); ok {
			srv.ID = id
		}
		if norm, nErr := servers.NormalizeFromStruct(srv, nil); nErr == nil {
			out[srvid] = norm
		}
	}
	return out, nil
}

func (s *Service) loadAllVLinks(ctx context.Context) ([]VLinkItem, map[string]int, error) {
	items, err := s.ListKeys(ctx, "vlinks/", false)
	if err != nil {
		return nil, nil, err
	}
	srvs, _ := s.loadAllServers(ctx)
	countBySrv := make(map[string]int)
	res := make([]VLinkItem, 0, len(items))
	for _, it := range items {
		rest := strings.TrimPrefix(it.Key, "vlinks/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			continue
		}
		srvid, name := rest[:slash], rest[slash+1:]
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		var vl vlinks.VLink
		if json.Unmarshal(env.Payload.Value, &vl) != nil {
			continue
		}
		vl.Name = name
		countBySrv[srvid]++
		res = append(res, VLinkItem{
			SRVID:      srvid,
			ServerName: srvs[srvid].Name,
			Key:        it.Key,
			VLink:      vl,
		})
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].SRVID != res[j].SRVID {
			return res[i].SRVID < res[j].SRVID
		}
		return res[i].VLink.Name < res[j].VLink.Name
	})
	return res, countBySrv, nil
}

func (s *Service) loadAllTunnels(ctx context.Context) (map[string]tunnels.Tunnel, error) {
	items, err := s.ListKeys(ctx, "tunnels/", false)
	if err != nil {
		return nil, err
	}
	out := make(map[string]tunnels.Tunnel, len(items))
	for _, it := range items {
		name := strings.TrimPrefix(it.Key, "tunnels/")
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		tun := tunnels.Tunnel{OSPFv2: true, OSPFv3: true}
		if json.Unmarshal(env.Payload.Value, &tun) != nil {
			continue
		}
		tun.Name = name
		out[name] = tun
	}
	return out, nil
}

func (s *Service) loadAllOSPFConfigs(ctx context.Context) map[string]ospf.Config {
	out := make(map[string]ospf.Config)
	items, err := s.ListKeys(ctx, "ospf/", false)
	if err != nil {
		return out
	}
	for _, it := range items {
		srvid := strings.TrimPrefix(it.Key, "ospf/")
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		cfg := ospf.DefaultConfig()
		if json.Unmarshal(env.Payload.Value, &cfg) == nil {
			out[srvid] = ospf.NormalizeConfig(cfg)
		}
	}
	return out
}

// CollectAllTelemetries busca /v1/railapp/telemetry de todos os servidores em paralelo (com cache de 4s).
func (s *Service) CollectAllTelemetries(ctx context.Context, srvs map[string]servers.Server, force bool) map[string]NodeTelemetry {
	s.telMu.RLock()
	if !force && len(s.telCache) > 0 && time.Since(s.telCachedAt) < 4*time.Second {
		cp := make(map[string]NodeTelemetry, len(s.telCache))
		for k, v := range s.telCache {
			cp[k] = v
		}
		s.telMu.RUnlock()
		return cp
	}
	s.telMu.RUnlock()

	localTel := s.fetchTelemetryURL(ctx, s.cfg.KVSyncAPI+"/v1/railapp/telemetry")
	localSRVID := localTel.LocalServer.SRVID

	result := make(map[string]NodeTelemetry, len(srvs))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for srvid, srv := range srvs {
		if srvid == localSRVID && localTel.Reachable {
			localTel.SRVID = srvid
			mu.Lock()
			result[srvid] = localTel
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(id string, target servers.Server) {
			defer wg.Done()
			tel := s.fetchServerTelemetry(ctx, target)
			tel.SRVID = id
			mu.Lock()
			result[id] = tel
			mu.Unlock()
		}(srvid, srv)
	}
	wg.Wait()

	s.telMu.Lock()
	s.telCache = make(map[string]NodeTelemetry, len(result))
	for k, v := range result {
		s.telCache[k] = v
	}
	s.telCachedAt = time.Now()
	s.telMu.Unlock()

	return result
}

func (s *Service) fetchServerTelemetry(ctx context.Context, srv servers.Server) NodeTelemetry {
	var candidates []string
	if srv.Lo4 != "" {
		candidates = append(candidates, fmt.Sprintf("http://%s:%d/v1/railapp/telemetry", srv.Lo4, servers.DefaultKVSyncPort))
	}
	for _, ep := range servers.ResolveEndpoints(srv.Address, servers.DefaultKVSyncPort) {
		candidates = append(candidates, fmt.Sprintf("http://%s/v1/railapp/telemetry", ep.HostPort()))
	}
	var lastErr string
	for _, u := range candidates {
		tel := s.fetchTelemetryURL(ctx, u)
		if tel.Reachable {
			return tel
		}
		lastErr = tel.Error
	}
	return NodeTelemetry{
		SRVID:       srv.SRVID,
		Reachable:   false,
		Error:       lastErr,
		LocalServer: srv,
		Services:    map[string]string{},
	}
}

func (s *Service) fetchTelemetryURL(ctx context.Context, rawURL string) NodeTelemetry {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return NodeTelemetry{Reachable: false, Endpoint: rawURL, Error: err.Error(), Services: map[string]string{}}
	}
	if s.cfg.KVSyncToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.KVSyncToken)
	}
	resp, err := s.telClient.Do(req)
	if err != nil {
		return NodeTelemetry{Reachable: false, Endpoint: rawURL, Error: err.Error(), Services: map[string]string{}}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return NodeTelemetry{Reachable: false, Endpoint: rawURL, Error: fmt.Sprintf("http %d", resp.StatusCode), Services: map[string]string{}}
	}
	var tel NodeTelemetry
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&tel); err != nil {
		return NodeTelemetry{Reachable: false, Endpoint: rawURL, Error: err.Error(), Services: map[string]string{}}
	}
	tel.Reachable = true
	tel.Endpoint = rawURL
	if tel.Services == nil {
		tel.Services = map[string]string{}
	}
	return tel
}

// Overview devolve o resumo consolidado da malha para o painel inicial e CLI `overview`.
func (s *Service) Overview(ctx context.Context) (OverviewResponse, error) {
	srvs, err := s.loadAllServers(ctx)
	if err != nil {
		return OverviewResponse{}, err
	}
	vls, vlCountBySrv, _ := s.loadAllVLinks(ctx)
	tuns, _ := s.loadAllTunnels(ctx)
	ospfCfgs := s.loadAllOSPFConfigs(ctx)
	tels := s.CollectAllTelemetries(ctx, srvs, false)

	// Status local do kvsync
	localTel := s.fetchTelemetryURL(ctx, s.cfg.KVSyncAPI+"/v1/railapp/telemetry")

	tunCountBySrv := make(map[string]int)
	activeTuns := 0
	for _, t := range tuns {
		if t.Status == "on" {
			activeTuns++
		}
		if t.ASRVID != "" {
			tunCountBySrv[t.ASRVID]++
		}
		if t.BSRVID != "" {
			tunCountBySrv[t.BSRVID]++
		}
	}

	var srvViews []ServerView
	onlineCount := 0
	var latSum float64
	var latCnt int

	var ids []string
	for id := range srvs {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		srv := srvs[id]
		tel := tels[id]
		if tel.Reachable {
			onlineCount++
		}
		cfg := ospf.DefaultConfig()
		if c, ok := ospfCfgs[id]; ok {
			cfg = c
		} else if tel.Reachable && tel.OSPFConfig.Status != "" {
			cfg = tel.OSPFConfig
		}
		if tel.OSPFStateAvailable {
			for _, ts := range tel.OSPFState.Tunnels {
				if ts.TxBestAvgUs > 0 {
					latSum += float64(ts.TxBestAvgUs) / 1000.0
					latCnt++
				}
			}
		}
		srvViews = append(srvViews, ServerView{
			Server:       srv,
			Telemetry:    tel,
			OSPFConfig:   cfg,
			VLinksCount:  vlCountBySrv[id],
			TunnelsCount: tunCountBySrv[id],
			Online:       tel.Reachable,
		})
	}

	avgLat := 0.0
	if latCnt > 0 {
		avgLat = float64(int((latSum/float64(latCnt))*100)) / 100.0
	}

	recentEvents, _ := s.ListEvents(ctx, EventQuery{Limit: 15, Desc: true})

	return OverviewResponse{
		CollectedAt:   time.Now().UTC().Format(time.RFC3339),
		LocalServer:   localTel.LocalServer,
		Workspace:     localTel.Workspace,
		Hash:          localTel.Hash,
		ActiveStreams: localTel.ActiveStreams,
		ServersTotal:  len(srvs),
		ServersOnline: onlineCount,
		VLinksTotal:   len(vls),
		TunnelsTotal:  len(tuns),
		TunnelsActive: activeTuns,
		AvgLatencyMS:  avgLat,
		RecentEvents:  recentEvents,
		Servers:       srvViews,
	}, nil
}

// ListServers devolve a lista enriquecida de servidores.
func (s *Service) ListServers(ctx context.Context) ([]ServerView, error) {
	ov, err := s.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return ov.Servers, nil
}

// UpdateServer valida e publica alterações em servers/<srvid> no kvsync.
func (s *Service) UpdateServer(ctx context.Context, srvid string, patch servers.Server) (servers.Server, string, error) {
	if !servers.ValidSRVID(srvid) {
		return servers.Server{}, "", fmt.Errorf("invalid srvid %q", srvid)
	}
	srvs, err := s.loadAllServers(ctx)
	if err != nil {
		return servers.Server{}, "", err
	}
	cur, exists := srvs[srvid]
	if !exists {
		return servers.Server{}, "", fmt.Errorf("server %s not found", srvid)
	}
	// Preserva campos imutáveis (id, srvid, crid, uuid, lo4, lo6, gps)
	if patch.Status != "" {
		cur.Status = patch.Status
	}
	if patch.Role != "" {
		cur.Role = patch.Role
	}
	if patch.Name != "" {
		cur.Name = patch.Name
	}
	if patch.Hostname != "" {
		cur.Hostname = patch.Hostname
	}
	if patch.Address != "" {
		cur.Address = patch.Address
	}
	cur.Description = patch.Description
	cur.ASN = patch.ASN

	norm, err := servers.NormalizeFromStruct(cur, nil)
	if err != nil {
		return servers.Server{}, "", err
	}
	ver, err := s.PutKey(ctx, "servers/"+srvid, "kvsync.server", 1, norm)
	return norm, ver, err
}

// ListVLinks lista todos os vlinks, opcionalmente filtrados por srvid.
func (s *Service) ListVLinks(ctx context.Context, srvidFilter string) ([]VLinkItem, error) {
	items, _, err := s.loadAllVLinks(ctx)
	if err != nil {
		return nil, err
	}
	if srvidFilter == "" {
		return items, nil
	}
	var out []VLinkItem
	for _, it := range items {
		if it.SRVID == srvidFilter {
			out = append(out, it)
		}
	}
	return out, nil
}

// PutVLink cria ou atualiza vlinks/<srvid>/<name> no kvsync.
func (s *Service) PutVLink(ctx context.Context, srvid, name string, vl vlinks.VLink) (vlinks.VLink, string, error) {
	if !servers.ValidSRVID(srvid) {
		return vlinks.VLink{}, "", fmt.Errorf("invalid srvid %q", srvid)
	}
	if !vlinks.ValidName(name) {
		return vlinks.VLink{}, "", fmt.Errorf("invalid vlink name %q", name)
	}
	vl.Name = name
	if vl.UUID == "" {
		vl.UUID = ini.Gen.GenerateAt(uuidv7.Level3, time.Now().UTC()).String()
	}
	norm, err := vlinks.ParseVLink("admin:"+name, name, vlinks.FormatINI(vl), false, nil)
	if err != nil {
		return vlinks.VLink{}, "", err
	}
	ver, err := s.PutKey(ctx, "vlinks/"+srvid+"/"+name, "kvsync.vlink", 1, norm)
	return norm, ver, err
}

// DeleteVLink remove vlinks/<srvid>/<name> via kvsync.
func (s *Service) DeleteVLink(ctx context.Context, srvid, name string) (string, error) {
	return s.DeleteKey(ctx, "vlinks/"+srvid+"/"+name)
}

// ListTunnels retorna todos os túneis enriquecidos com custos/latências OSPF das duas pontas.
func (s *Service) ListTunnels(ctx context.Context) ([]TunnelView, error) {
	srvs, err := s.loadAllServers(ctx)
	if err != nil {
		return nil, err
	}
	tuns, err := s.loadAllTunnels(ctx)
	if err != nil {
		return nil, err
	}
	tels := s.CollectAllTelemetries(ctx, srvs, false)

	var names []string
	for n := range tuns {
		names = append(names, n)
	}
	sort.Strings(names)

	out := make([]TunnelView, 0, len(names))
	for _, n := range names {
		t := tuns[n]
		tv := TunnelView{
			Tunnel: t,
			AName:  srvs[t.ASRVID].Name,
			BName:  srvs[t.BSRVID].Name,
		}
		if telA, ok := tels[t.ASRVID]; ok && telA.OSPFStateAvailable {
			if ts, ok := telA.OSPFState.Tunnels[n]; ok {
				tv.CostAB = int(ts.AppliedCost)
				tv.RTTMinMS = roundMS(ts.RTTMinUs)
				tv.TxABMS = roundMS(ts.TxBestAvgUs)
				tv.ModeA = ts.Mode
				tv.FailsA = ts.ConsecutiveFailures
			}
		}
		if telB, ok := tels[t.BSRVID]; ok && telB.OSPFStateAvailable {
			if ts, ok := telB.OSPFState.Tunnels[n]; ok {
				tv.CostBA = int(ts.AppliedCost)
				if tv.RTTMinMS == 0 {
					tv.RTTMinMS = roundMS(ts.RTTMinUs)
				}
				tv.TxBAMS = roundMS(ts.TxBestAvgUs)
				tv.ModeB = ts.Mode
				tv.FailsB = ts.ConsecutiveFailures
			}
		}
		out = append(out, tv)
	}
	return out, nil
}

// UpdateTunnel atualiza campos editáveis de um túnel existente em tunnels/<name>.
func (s *Service) UpdateTunnel(ctx context.Context, name string, patch map[string]any) (tunnels.Tunnel, string, error) {
	tuns, err := s.loadAllTunnels(ctx)
	if err != nil {
		return tunnels.Tunnel{}, "", err
	}
	cur, ok := tuns[name]
	if !ok {
		return tunnels.Tunnel{}, "", fmt.Errorf("tunnel %q not found", name)
	}
	if v, ok := patch["status"].(string); ok && (v == "on" || v == "off") {
		cur.Status = v
	}
	if v, ok := patch["ospfv2"].(bool); ok {
		cur.OSPFv2 = v
	}
	if v, ok := patch["ospfv3"].(bool); ok {
		cur.OSPFv3 = v
	}
	if v, ok := patch["bgp"].(bool); ok {
		cur.BGP = v
	}
	if v, ok := patch["description"].(string); ok {
		cur.Description = v
	}
	if v, ok := patch["mtu"].(float64); ok && v > 0 {
		cur.MTU = int(v)
	}
	norm, err := tunnels.ParseTunnel("admin:"+name, name, tunnels.FormatINI(cur), false, nil)
	if err != nil {
		return tunnels.Tunnel{}, "", err
	}
	ver, err := s.PutKey(ctx, "tunnels/"+name, "kvsync.tunnel", 1, norm)
	return norm, ver, err
}

// DeleteTunnel remove tunnels/<name> via kvsync.
func (s *Service) DeleteTunnel(ctx context.Context, name string) (string, error) {
	return s.DeleteKey(ctx, "tunnels/"+name)
}

// PlanMesh dispara o planejador auto-mesh no daemon kvsync local.
func (s *Service) PlanMesh(ctx context.Context, apply bool) (json.RawMessage, error) {
	p := "/v1/railapp/mesh-plan"
	if apply {
		p += "?apply=1"
	}
	raw, code, err := s.doKVRequest(ctx, http.MethodPost, p, nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("mesh-plan status %d: %s", code, strings.TrimSpace(string(raw)))
	}
	return json.RawMessage(raw), nil
}

// PutOSPFConfig grava ospf/<srvid> no kvsync, propagando /etc/railapp/ospf.ini para o nó alvo.
func (s *Service) PutOSPFConfig(ctx context.Context, srvid string, cfg ospf.Config) (ospf.Config, string, error) {
	if !servers.ValidSRVID(srvid) {
		return ospf.Config{}, "", fmt.Errorf("invalid srvid %q", srvid)
	}
	norm := ospf.NormalizeConfig(cfg)
	ver, err := s.PutKey(ctx, "ospf/"+srvid, "kvsync.ospf", 1, norm)
	return norm, ver, err
}

// Topology monta o grafo OSPF completo e a matriz all-pairs de menores custos relativos.
func (s *Service) Topology(ctx context.Context) (TopologySnapshot, error) {
	srvs, err := s.loadAllServers(ctx)
	if err != nil {
		return TopologySnapshot{}, err
	}
	tuns, _ := s.loadAllTunnels(ctx)
	tels := s.CollectAllTelemetries(ctx, srvs, false)
	localTel := s.fetchTelemetryURL(ctx, s.cfg.KVSyncAPI+"/v1/railapp/telemetry")

	lsdbRaw := queryLocalOSPFLSDB(ctx)
	return BuildTopology(localTel.LocalServer.SRVID, srvs, tuns, tels, lsdbRaw), nil
}

func queryLocalOSPFLSDB(ctx context.Context) []byte {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "vtysh", "-c", "show ip ospf database router json").Output()
	if err != nil {
		return nil
	}
	return out
}

// EventQuery parametriza a leitura do log histórico do kvsync.
type EventQuery struct {
	Key    string
	Prefix string
	Last   string
	Limit  int
	Desc   bool
	After  string
}

// ListEvents consulta o log completo de mutações do kvsync.
func (s *Service) ListEvents(ctx context.Context, q EventQuery) ([]EventRecord, error) {
	vals := url.Values{}
	if q.Key != "" {
		vals.Set("key", q.Key)
	}
	if q.Last != "" {
		vals.Set("last", q.Last)
	}
	if q.Desc {
		vals.Set("desc", "1")
	}
	if q.After != "" {
		vals.Set("after", q.After)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	vals.Set("limit", strconv.Itoa(limit))
	vals.Set("envelope", "1")

	raw, code, err := s.doKVRequest(ctx, http.MethodGet, s.wsPath("/log")+"?"+vals.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("kvsync GET /log status %d: %s", code, strings.TrimSpace(string(raw)))
	}
	var resp struct {
		Items []struct {
			Version  string          `json:"version"`
			Key      string          `json:"key"`
			Status   int             `json:"status"`
			Envelope json.RawMessage `json:"envelope"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	events := make([]EventRecord, 0, len(resp.Items))
	for _, it := range resp.Items {
		if q.Prefix != "" && !strings.HasPrefix(it.Key, q.Prefix) {
			continue
		}
		if ev, ok := decodeEnvelopeEvent(it.Envelope, true); ok {
			events = append(events, ev)
		} else {
			events = append(events, EventRecord{
				Version: it.Version,
				Key:     it.Key,
				Status:  it.Status,
			})
		}
	}
	return events, nil
}

func decodeEnvelopeEvent(raw json.RawMessage, includeRaw bool) (EventRecord, bool) {
	if len(raw) == 0 {
		return EventRecord{}, false
	}
	var env kvsync.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return EventRecord{}, false
	}
	ts := env.Event.ISO
	if ts == "" && env.Event.UTS > 0 {
		ts = time.Unix(env.Event.UTS, 0).UTC().Format(time.RFC3339)
	}
	ev := EventRecord{
		Version:   env.UUID,
		Key:       env.Payload.Key,
		Status:    env.Payload.Status,
		Type:      env.Type,
		From:      env.From,
		Step:      env.Step,
		SID:       env.SID,
		Space:     env.Space,
		Timestamp: ts,
		Value:     env.Payload.Value,
	}
	if includeRaw {
		ev.Envelope = raw
	}
	return ev, true
}

// ExecCommand dispara um comando remoto via kvsync para um servidor ou para todos ("all").
func (s *Service) ExecCommand(
	ctx context.Context,
	target string,
	action string,
	params map[string]string,
	requestedBy string,
	wait time.Duration,
) ([]CommandRecord, error) {
	srvs, err := s.loadAllServers(ctx)
	if err != nil {
		return nil, err
	}
	var targets []string
	if strings.EqualFold(strings.TrimSpace(target), "all") || target == "*" {
		for id, srv := range srvs {
			if srv.Status == "on" {
				targets = append(targets, id)
			}
		}
		sort.Strings(targets)
	} else {
		if !servers.ValidSRVID(target) {
			// Permite passar nome do servidor (ex.: cloud01)
			found := ""
			for id, srv := range srvs {
				if strings.EqualFold(srv.Name, target) || strings.EqualFold(srv.Hostname, target) {
					found = id
					break
				}
			}
			if found == "" {
				return nil, fmt.Errorf("unknown target server %q", target)
			}
			target = found
		}
		targets = []string{target}
	}

	if params == nil {
		params = map[string]string{}
	}
	if requestedBy == "" {
		requestedBy = "railapp-admin"
	}

	now := time.Now().UTC()
	records := make([]CommandRecord, 0, len(targets))
	for _, tid := range targets {
		cmdID := ini.Gen.GenerateAt(uuidv7.Level3, time.Now().UTC()).String()
		cmd := kvmesh.RemoteCommand{
			ID:          cmdID,
			TargetSRVID: tid,
			Action:      action,
			Params:      params,
			RequestedBy: requestedBy,
			RequestedAt: now.Format(time.RFC3339),
		}
		if _, err := s.PutKey(ctx, "commands/"+tid+"/"+cmdID, "kvsync.command", 1, cmd); err != nil {
			return records, err
		}
		records = append(records, CommandRecord{Command: cmd, Pending: true})
	}

	if wait > 0 {
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			allDone := true
			for i := range records {
				if !records[i].Pending {
					continue
				}
				resKey := "command_results/" + records[i].Command.TargetSRVID + "/" + records[i].Command.ID
				env, ok, _ := s.GetKey(ctx, resKey, false)
				if ok {
					var res kvmesh.RemoteCommandResult
					if json.Unmarshal(env.Payload.Value, &res) == nil {
						records[i].Result = &res
						records[i].Pending = false
						continue
					}
				}
				allDone = false
			}
			if allDone {
				break
			}
			select {
			case <-ctx.Done():
				return records, nil
			case <-time.After(350 * time.Millisecond):
			}
		}
	}

	return records, nil
}

// ListCommands lista o histórico de comandos remotos e seus resultados.
func (s *Service) ListCommands(ctx context.Context, limit int) ([]CommandRecord, error) {
	reqItems, err := s.ListKeys(ctx, "commands/", false)
	if err != nil {
		return nil, err
	}
	resItems, _ := s.ListKeys(ctx, "command_results/", false)
	resByKey := make(map[string]kvmesh.RemoteCommandResult, len(resItems))
	for _, it := range resItems {
		rest := strings.TrimPrefix(it.Key, "command_results/")
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		var r kvmesh.RemoteCommandResult
		if json.Unmarshal(env.Payload.Value, &r) == nil {
			resByKey[rest] = r
		}
	}

	out := make([]CommandRecord, 0, len(reqItems))
	for _, it := range reqItems {
		rest := strings.TrimPrefix(it.Key, "commands/")
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) != nil {
			continue
		}
		var cmd kvmesh.RemoteCommand
		if json.Unmarshal(env.Payload.Value, &cmd) != nil {
			continue
		}
		rec := CommandRecord{Command: cmd, Pending: true}
		if r, ok := resByKey[rest]; ok {
			cp := r
			rec.Result = &cp
			rec.Pending = false
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Command.ID > out[j].Command.ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
