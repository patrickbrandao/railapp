package kvmesh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

const DefaultWorkspace = "railapp"

// Config reúne os diretórios e opções operacionais do orquestrador kvmesh.
type Config struct {
	Workspace     string
	EtcDir        string // padrão /etc/railapp
	MachineIDPath string // padrão /etc/machine-id
	DefaultPort   int    // padrão 48100
	AutoMesh      bool   // quando true, o core ativo de menor srvid planeja túneis automaticamente
	Logf          func(format string, args ...any)
}

func (c *Config) setDefaults() {
	if c.Workspace == "" {
		c.Workspace = DefaultWorkspace
	}
	if c.EtcDir == "" {
		c.EtcDir = "/etc/railapp"
	}
	if c.MachineIDPath == "" {
		c.MachineIDPath = servers.DefaultMachineIDPath
	}
	if c.DefaultPort <= 0 {
		c.DefaultPort = servers.DefaultKVSyncPort
	}
	if c.Logf == nil {
		c.Logf = func(string, ...any) {}
	}
}

func (c Config) ServerINIPath() string { return filepath.Join(c.EtcDir, "server.ini") }
func (c Config) ServersDir() string    { return filepath.Join(c.EtcDir, "servers") }
func (c Config) VLinksDir() string     { return filepath.Join(c.EtcDir, "vlinks") }
func (c Config) TunnelsDir() string    { return filepath.Join(c.EtcDir, "tunnels") }

// Orchestrator coordena a sincronia de servidores, vlinks, túneis e conexões por role sobre o kvsync.
type Orchestrator struct {
	cfg             Config
	engine          *kvsync.Engine
	mu              sync.Mutex
	triggerCh       chan struct{}
	appliedVLinkVer map[string]string
}

// NewOrchestrator instancia e conecta o Orchestrator aos eventos do Engine kvsync.
func NewOrchestrator(cfg Config, engine *kvsync.Engine) *Orchestrator {
	cfg.setDefaults()
	o := &Orchestrator{
		cfg:       cfg,
		engine:    engine,
		triggerCh: make(chan struct{}, 1),
	}
	engine.Store().OnKeyChange(func(workspace, key, version string, status int, value json.RawMessage) {
		if workspace == o.cfg.Workspace {
			o.TriggerReconcile()
		}
	})
	return o
}

// TriggerReconcile solicita reconciliação assíncrona imediata.
func (o *Orchestrator) TriggerReconcile() {
	select {
	case o.triggerCh <- struct{}{}:
	default:
	}
}

// Run executa o laço contínuo de materialização, publicação de vlinks, topologia de pares e auto-mesh.
func (o *Orchestrator) Run(ctx context.Context) {
	_ = o.ReconcileOnce()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-o.triggerCh:
			// Pequeno debounce de 80ms para agrupar rajadas de chaves recebidas no stream
			select {
			case <-ctx.Done():
				return
			case <-time.After(80 * time.Millisecond):
			}
			_ = o.ReconcileOnce()
		case <-ticker.C:
			_ = o.ReconcileOnce()
		}
	}
}

// ReconcileOnce executa um ciclo atômico completo de reconciliação local e de malha.
func (o *Orchestrator) ReconcileOnce() error {
	o.mu.Lock()
	defer o.mu.Unlock()

	localSrv, activeServers, err := o.materializeServersLocked()
	if err != nil {
		o.cfg.Logf("kvmesh materialize servers error: %v", err)
		return err
	}

	if localSrv.ID >= 1 && localSrv.SRVID != "" {
		if err := o.syncVLinksBidirectionalLocked(localSrv.SRVID); err != nil {
			o.cfg.Logf("kvmesh sync vlinks error: %v", err)
		}
		if err := o.materializeTunnelsLocked(localSrv.SRVID); err != nil {
			o.cfg.Logf("kvmesh materialize tunnels error: %v", err)
		}
		if err := o.materializeOSPFLocked(localSrv.SRVID); err != nil {
			o.cfg.Logf("kvmesh materialize ospf error: %v", err)
		}
		if err := o.reconcileMeshPeersLocked(localSrv, activeServers); err != nil {
			o.cfg.Logf("kvmesh reconcile peers error: %v", err)
		}
		if err := o.processRemoteCommandsLocked(localSrv.SRVID); err != nil {
			o.cfg.Logf("kvmesh remote commands error: %v", err)
		}
		if o.cfg.AutoMesh && o.isAutoMeshLeader(localSrv, activeServers) {
			if _, err := o.planAndApplyAutoMeshLocked(); err != nil {
				o.cfg.Logf("kvmesh auto-mesh error: %v", err)
			}
		}
	}
	return nil
}

// BootstrapLocal inaugura o cluster como servidor fundador id=1, srvid=001, role=core (servers.md 7.2).
func (o *Orchestrator) BootstrapLocal(hostnameFallback string) (servers.Server, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	myCRID, err := ini.ReadStrictMachineID(o.cfg.MachineIDPath)
	if err != nil {
		return servers.Server{}, err
	}
	localSrv, err := servers.LoadLocalServer(o.cfg.ServerINIPath(), o.cfg.MachineIDPath, false, nil)
	if err != nil {
		return servers.Server{}, err
	}

	// Confere chaves servers/* existentes (ativas ou deletadas)
	existing, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "servers/",
		IncludeDeleted:  true,
		IncludeEnvelope: true,
	})
	if err != nil {
		return servers.Server{}, err
	}
	if len(existing) > 0 {
		// Idempotência: se existe apenas servers/001 ativo já pertencente ao nosso crid, retorna-o
		if len(existing) == 1 && existing[0].Key == "servers/001" && existing[0].Status == 1 {
			if s, ok := decodeServerFromKeyItem(existing[0]); ok && s.CRID == myCRID {
				_ = servers.WriteServerINI(o.cfg.ServerINIPath(), s)
				_ = servers.WriteInventoryINI(o.cfg.ServersDir(), s)
				return s, nil
			}
		}
		return servers.Server{}, fmt.Errorf("cannot bootstrap: workspace %q already contains %d server key(s)", o.cfg.Workspace, len(existing))
	}
	if localSrv.ID > 1 {
		return servers.Server{}, fmt.Errorf("cannot bootstrap: local server.ini already has id=%d", localSrv.ID)
	}

	localSrv.ID = 1
	localSrv.SRVID = "001"
	localSrv.CRID = myCRID
	localSrv.Role = "core" // obrigatório no fundador id=1
	if localSrv.Status == "" {
		localSrv.Status = "on"
	}
	if localSrv.Name == "" {
		localSrv.Name = "srv-001"
	}
	if localSrv.Hostname == "" && hostnameFallback != "" {
		if h, ok := servers.NormalizeHostname(hostnameFallback); ok {
			localSrv.Hostname = h
		}
	}
	localSrv.Lo4, localSrv.Lo6 = servers.ComputeLoopbacks(1)

	normSrv, err := servers.NormalizeFromStruct(localSrv, nil)
	if err != nil {
		return servers.Server{}, err
	}

	if _, out, err := o.engine.PutLocal(o.cfg.Workspace, "servers/001", "kvsync.server", 1, 0, normSrv); err != nil {
		return servers.Server{}, err
	} else if out.Result != kvsync.ResultInserted {
		return servers.Server{}, fmt.Errorf("bootstrap PutLocal unexpected result: %s (%s)", out.Result, out.Reason)
	}

	if err := servers.WriteServerINI(o.cfg.ServerINIPath(), normSrv); err != nil {
		return servers.Server{}, err
	}
	if err := servers.WriteInventoryINI(o.cfg.ServersDir(), normSrv); err != nil {
		return servers.Server{}, err
	}
	_ = o.publishLocalVLinksLocked(normSrv.SRVID)
	return normSrv, nil
}

// JoinViaSeed executa o ciclo de associação (join) contra um servidor semente (servers.md 7.3).
func (o *Orchestrator) JoinViaSeed(ctx context.Context, seedRaw, hostnameFallback string) (servers.Server, error) {
	eps := servers.ResolveEndpoints(seedRaw, o.cfg.DefaultPort)
	if len(eps) == 0 {
		return servers.Server{}, fmt.Errorf("invalid seed address %q", seedRaw)
	}
	seedEP := eps[0]
	baseHTTP := fmt.Sprintf("http://%s", seedEP.HostPort())

	myCRID, err := ini.ReadStrictMachineID(o.cfg.MachineIDPath)
	if err != nil {
		return servers.Server{}, err
	}
	if _, err := ini.ReadStrictGPSLocation(""); err != nil {
		return servers.Server{}, err
	}
	localDraft, err := servers.LoadLocalServer(o.cfg.ServerINIPath(), o.cfg.MachineIDPath, false, nil)
	if err != nil {
		return servers.Server{}, err
	}

	// Abre também stream temporário para receber atualizações concorrentes em tempo real durante a janela de 1,5s
	_ = o.engine.UpsertAndSyncPeer(kvsync.PeerConfig{
		Name:       "seed-join",
		Scheme:     "http",
		Host:       seedEP.Host,
		Port:       seedEP.Port,
		Enabled:    true,
		Workspaces: []string{o.cfg.Workspace},
	})
	defer func() {
		_ = o.engine.RemovePeer("seed-join")
	}()

	client := &http.Client{Timeout: 10 * time.Second}

	for attempt := 1; attempt <= 15; attempt++ {
		if ctx.Err() != nil {
			return servers.Server{}, ctx.Err()
		}
		if err := o.engine.SyncOnceFromHTTP(ctx, baseHTTP, "", o.cfg.Workspace); err != nil {
			return servers.Server{}, fmt.Errorf("sync from seed %s failed: %w", baseHTTP, err)
		}

		items, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
			Prefix:          "servers/",
			IncludeDeleted:  true,
			IncludeEnvelope: true,
		})
		if err != nil {
			return servers.Server{}, err
		}

		// 2. Reassociação idempotente por crid
		var existingMatch *servers.Server
		everExisted := make(map[int]bool)
		deletedIDs := make(map[int]bool)
		activeIDs := make(map[int]bool)

		for _, it := range items {
			srvid := strings.TrimPrefix(it.Key, "servers/")
			id, ok := servers.ParseSRVID(srvid)
			if !ok {
				continue
			}
			everExisted[id] = true
			if it.Status == 0 {
				deletedIDs[id] = true
				continue
			}
			activeIDs[id] = true
			if s, ok := decodeServerFromKeyItem(it); ok && s.CRID == myCRID {
				if existingMatch == nil || s.ID < existingMatch.ID {
					cp := s
					existingMatch = &cp
				}
			}
		}

		var chosenID int
		var chosenUUID string
		isRejoin := false

		if existingMatch != nil {
			chosenID = existingMatch.ID
			chosenUUID = existingMatch.UUID
			isRejoin = true
		} else {
			// 3.1 Menor id 1..999 nunca usado
			for id := 1; id <= 999; id++ {
				if !everExisted[id] {
					chosenID = id
					break
				}
			}
			// 3.2 Se todos já existiram, menor id deletado (status==0)
			if chosenID == 0 {
				for id := 1; id <= 999; id++ {
					if deletedIDs[id] && !activeIDs[id] {
						chosenID = id
						break
					}
				}
			}
			if chosenID == 0 {
				return servers.Server{}, errors.New("mesh capacity exhausted: all 999 server IDs are active")
			}
			chosenUUID = localDraft.UUID
			if chosenUUID == "" {
				chosenUUID = ini.NewUUIDv7()
			}
		}

		srvid := servers.FormatSRVID(chosenID)
		lo4, lo6 := servers.ComputeLoopbacks(chosenID)
		cand := localDraft
		cand.ID = chosenID
		cand.SRVID = srvid
		cand.UUID = chosenUUID
		cand.CRID = myCRID
		cand.Lo4 = lo4
		cand.Lo6 = lo6
		if cand.Status == "" {
			cand.Status = "on"
		}
		if cand.Name == "" || strings.HasPrefix(cand.Name, "srv-") {
			if existingMatch != nil && existingMatch.Name != "" && cand.Name == "" {
				cand.Name = existingMatch.Name
			} else if cand.Name == "" {
				cand.Name = "srv-" + srvid
			}
		}
		if cand.Hostname == "" {
			if existingMatch != nil && existingMatch.Hostname != "" {
				cand.Hostname = existingMatch.Hostname
			} else if hostnameFallback != "" {
				if h, ok := servers.NormalizeHostname(hostnameFallback); ok {
					cand.Hostname = h
				}
			}
		}
		if cand.Address == "" && existingMatch != nil && existingMatch.Address != "" {
			cand.Address = existingMatch.Address
		}

		normSrv, err := servers.NormalizeFromStruct(cand, nil)
		if err != nil {
			return servers.Server{}, err
		}

		// Se reassociação sem nenhuma mudança cadastral, não precisa aguardar janela de disputa
		if isRejoin && existingMatch != nil && *existingMatch == normSrv {
			_ = o.ReconcileOnce()
			return normSrv, nil
		}

		// 4. Publica localmente e envia imediatamente ao par semente
		env, _, err := o.engine.PutLocal(o.cfg.Workspace, "servers/"+srvid, "kvsync.server", 1, 0, normSrv)
		if err != nil {
			return servers.Server{}, err
		}
		if err := pushSingleEnvelopeHTTP(ctx, client, baseHTTP, o.cfg.Workspace, env, o.engine.AgentUUID()); err != nil {
			return servers.Server{}, fmt.Errorf("push claim to seed failed: %w", err)
		}

		// Janela obrigatória de confirmação de 1,5s (servers.md seção 7.3 item 4)
		select {
		case <-ctx.Done():
			return servers.Server{}, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}

		_ = o.engine.SyncOnceFromHTTP(ctx, baseHTTP, "", o.cfg.Workspace)
		winner, err := fetchSeedServerKey(ctx, client, baseHTTP, o.cfg.Workspace, srvid)
		if err == nil && winner.CRID == myCRID {
			if err := o.ReconcileOnce(); err != nil {
				return servers.Server{}, err
			}
			return normSrv, nil
		}

		// Perdeu corrida otimista: aguarda backoff aleatório 200ms..1000ms e tenta próximo ID
		backoff := time.Duration(200+rand.IntN(801)) * time.Millisecond
		o.cfg.Logf("join optimistic race lost on srvid=%s; backing off %v and retrying", srvid, backoff)
		select {
		case <-ctx.Done():
			return servers.Server{}, ctx.Err()
		case <-time.After(backoff):
		}
	}

	return servers.Server{}, errors.New("join failed after maximum optimistic concurrency retries")
}

// PlanMesh calcula os túneis auto-mesh e, se apply==true, publica-os no kvsync.
func (o *Orchestrator) PlanMesh(apply bool) ([]tunnels.Tunnel, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if apply {
		return o.planAndApplyAutoMeshLocked()
	}
	allSrvs, vlinksBySrv, existingTuns, err := o.collectMeshStateLocked()
	if err != nil {
		return nil, err
	}
	return PlanAutoMesh(allSrvs, vlinksBySrv, existingTuns)
}

func (o *Orchestrator) planAndApplyAutoMeshLocked() ([]tunnels.Tunnel, error) {
	allSrvs, vlinksBySrv, existingTuns, err := o.collectMeshStateLocked()
	if err != nil {
		return nil, err
	}

	// Regrava chaves existentes cujo esquema JSON no kvsync esteja desatualizado (ex.: migração v0.2 -> v0.3 com 65 chaves)
	var updated []tunnels.Tunnel
	tItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "tunnels/",
		IncludeDeleted:  false,
		IncludeEnvelope: true,
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(tItems, func(i, j int) bool { return tItems[i].Key < tItems[j].Key })
	for _, it := range tItems {
		name := strings.TrimPrefix(it.Key, "tunnels/")
		tun, ok := existingTuns[name]
		if !ok {
			continue
		}
		canonBytes, mErr := json.Marshal(tun)
		if mErr != nil {
			continue
		}
		var env kvsync.Envelope
		if json.Unmarshal(it.Envelope, &env) == nil && bytes.Equal(bytes.TrimSpace(env.Payload.Value), canonBytes) {
			continue
		}
		if _, _, pErr := o.engine.PutLocal(o.cfg.Workspace, "tunnels/"+tun.Name, "kvsync.tunnel", 1, 0, tun); pErr != nil {
			return updated, pErr
		}
		o.cfg.Logf("auto-mesh upgraded tunnel schema %s (id=%d, ospfv2=%t, ospfv3=%t, bgp=%t)", tun.Name, tun.TunnelID, tun.OSPFv2, tun.OSPFv3, tun.BGP)
		updated = append(updated, tun)
	}

	planned, err := PlanAutoMesh(allSrvs, vlinksBySrv, existingTuns)
	if err != nil {
		return updated, err
	}
	for _, tun := range planned {
		if _, _, err := o.engine.PutLocal(o.cfg.Workspace, "tunnels/"+tun.Name, "kvsync.tunnel", 1, 0, tun); err != nil {
			return append(updated, planned...), err
		}
		o.cfg.Logf("auto-mesh published tunnel %s (id=%d, mtu=%d)", tun.Name, tun.TunnelID, tun.MTU)
	}
	out := append(updated, planned...)
	if len(out) > 0 {
		if mySrv, _, err := o.materializeServersLocked(); err == nil && mySrv.SRVID != "" {
			_ = o.materializeTunnelsLocked(mySrv.SRVID)
		}
	}
	return out, nil
}

func (o *Orchestrator) collectMeshStateLocked() (
	map[string]servers.Server,
	map[string]map[string]vlinks.VLink,
	map[string]tunnels.Tunnel,
	error,
) {
	allSrvs := make(map[string]servers.Server)
	sItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "servers/",
		IncludeDeleted:  false,
		IncludeEnvelope: true,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, it := range sItems {
		if s, ok := decodeServerFromKeyItem(it); ok {
			allSrvs[s.SRVID] = s
		}
	}

	vlinksBySrv := make(map[string]map[string]vlinks.VLink)
	vItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "vlinks/",
		IncludeDeleted:  false,
		IncludeEnvelope: true,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, it := range vItems {
		// chave: vlinks/<srvid>/<name>
		rest := strings.TrimPrefix(it.Key, "vlinks/")
		slash := strings.IndexByte(rest, '/')
		if slash <= 0 {
			continue
		}
		srvid, name := rest[:slash], rest[slash+1:]
		if !servers.ValidSRVID(srvid) || !vlinks.ValidName(name) {
			continue
		}
		if vl, ok := decodeVLinkFromKeyItem(it, name); ok {
			if vlinksBySrv[srvid] == nil {
				vlinksBySrv[srvid] = make(map[string]vlinks.VLink)
			}
			vlinksBySrv[srvid][name] = vl
		}
	}

	existingTuns := make(map[string]tunnels.Tunnel)
	tItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "tunnels/",
		IncludeDeleted:  false,
		IncludeEnvelope: true,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, it := range tItems {
		name := strings.TrimPrefix(it.Key, "tunnels/")
		if tun, ok := decodeTunnelFromKeyItem(it, name); ok {
			existingTuns[name] = tun
		}
	}

	return allSrvs, vlinksBySrv, existingTuns, nil
}

func (o *Orchestrator) isAutoMeshLeader(localSrv servers.Server, active map[string]servers.Server) bool {
	if localSrv.Role != "core" || !servers.IsEligible(localSrv, active) {
		return false
	}
	for _, s := range active {
		if s.Role == "core" && servers.IsEligible(s, active) && s.SRVID < localSrv.SRVID {
			return false
		}
	}
	return true
}

func (o *Orchestrator) materializeServersLocked() (servers.Server, map[string]servers.Server, error) {
	localSrv, err := servers.LoadLocalServer(o.cfg.ServerINIPath(), o.cfg.MachineIDPath, true, nil)
	if err != nil {
		return servers.Server{}, nil, err
	}

	items, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "servers/",
		IncludeDeleted:  true,
		IncludeEnvelope: true,
	})
	if err != nil {
		return localSrv, nil, err
	}

	active := make(map[string]servers.Server)
	var myMatches []servers.Server

	for _, it := range items {
		srvid := strings.TrimPrefix(it.Key, "servers/")
		if !servers.ValidSRVID(srvid) {
			continue
		}
		invPath := filepath.Join(o.cfg.ServersDir(), srvid+".ini")
		if it.Status == 0 {
			_ = os.Remove(invPath)
			continue
		}
		srv, ok := decodeServerFromKeyItem(it)
		if !ok {
			continue
		}
		active[srvid] = srv
		if srv.CRID == localSrv.CRID {
			myMatches = append(myMatches, srv)
		}
		writeIfChanged(invPath, 0o755, 0o644, servers.FormatINI(srv))
	}

	if len(myMatches) > 0 {
		sort.Slice(myMatches, func(i, j int) bool { return myMatches[i].ID < myMatches[j].ID })
		if len(myMatches) > 1 {
			o.cfg.Logf("CRITICAL: duplicate active server records for local crid %s; selecting lowest srvid=%s", localSrv.CRID, myMatches[0].SRVID)
		}
		localGPS := localSrv.GPS
		localSrv = myMatches[0]
		// Republica o próprio registro quando gps divergir de /etc/gps-location (servers.md 5.3 item 5)
		if localSrv.GPS != localGPS {
			upd := localSrv
			upd.GPS = localGPS
			if norm, nErr := servers.NormalizeFromStruct(upd, nil); nErr != nil {
				o.cfg.Logf("gps republish for srvid=%s skipped: %v", localSrv.SRVID, nErr)
			} else if _, _, pErr := o.engine.PutLocal(o.cfg.Workspace, "servers/"+norm.SRVID, "kvsync.server", 1, 0, norm); pErr != nil {
				o.cfg.Logf("gps republish for srvid=%s failed: %v", localSrv.SRVID, pErr)
			} else {
				o.cfg.Logf("republished servers/%s with gps=%s (was %q)", norm.SRVID, norm.GPS, localSrv.GPS)
				localSrv = norm
				active[norm.SRVID] = norm
				writeIfChanged(filepath.Join(o.cfg.ServersDir(), norm.SRVID+".ini"), 0o755, 0o644, servers.FormatINI(norm))
			}
		}
		writeIfChanged(o.cfg.ServerINIPath(), 0o755, 0o644, servers.FormatINI(localSrv))
	}

	// Remove arquivos <srvid>.ini órfãos quando já associado
	if localSrv.ID >= 1 {
		if files, fErr := ini.ListINIFiles(o.cfg.ServersDir()); fErr == nil {
			for _, f := range files {
				base := strings.TrimSuffix(filepath.Base(f), ".ini")
				if servers.ValidSRVID(base) {
					if _, ok := active[base]; !ok {
						_ = os.Remove(f)
					}
				}
			}
		}
	}

	return localSrv, active, nil
}

func (o *Orchestrator) publishLocalVLinksLocked(mySRVID string) error {
	localMap, err := vlinks.LoadVLinksDir(o.cfg.VLinksDir(), true, nil)
	if err != nil {
		return err
	}

	pfx := "vlinks/" + mySRVID + "/"
	existingItems, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          pfx,
		IncludeDeleted:  true,
		IncludeEnvelope: true,
	})
	if err != nil {
		return err
	}
	existingByName := make(map[string]kvsync.KeyItem)
	for _, it := range existingItems {
		name := strings.TrimPrefix(it.Key, pfx)
		existingByName[name] = it
	}

	for name, vl := range localMap {
		newBytes, _ := json.Marshal(vl)
		if cur, ok := existingByName[name]; ok && cur.Status == 1 {
			var env kvsync.Envelope
			if json.Unmarshal(cur.Envelope, &env) == nil && bytes.Equal(bytes.TrimSpace(env.Payload.Value), newBytes) {
				continue
			}
		}
		if _, _, err := o.engine.PutLocal(o.cfg.Workspace, pfx+name, "kvsync.vlink", 1, 0, vl); err != nil {
			return err
		}
	}

	for name, cur := range existingByName {
		if cur.Status > 0 {
			if _, exists := localMap[name]; !exists {
				_, _, _ = o.engine.DeleteLocal(o.cfg.Workspace, pfx+name, "kvsync.vlink")
			}
		}
	}
	return nil
}

func (o *Orchestrator) materializeTunnelsLocked(mySRVID string) error {
	items, _, err := o.engine.Store().ListKeys(o.cfg.Workspace, kvsync.KeysQuery{
		Prefix:          "tunnels/",
		IncludeDeleted:  true,
		IncludeEnvelope: true,
	})
	if err != nil {
		return err
	}

	wanted := make(map[string]bool)
	for _, it := range items {
		name := strings.TrimPrefix(it.Key, "tunnels/")
		tunPath := filepath.Join(o.cfg.TunnelsDir(), name+".ini")
		if it.Status == 0 {
			_ = os.Remove(tunPath)
			continue
		}
		tun, ok := decodeTunnelFromKeyItem(it, name)
		if !ok {
			continue
		}
		if tunnels.LocalRole(tun, mySRVID) == "" {
			_ = os.Remove(tunPath)
			continue
		}
		wanted[name] = true
		writeIfChanged(tunPath, 0o700, 0o600, tunnels.FormatINI(tun))
	}

	if files, fErr := ini.ListINIFiles(o.cfg.TunnelsDir()); fErr == nil {
		for _, f := range files {
			base := strings.TrimSuffix(filepath.Base(f), ".ini")
			if !wanted[base] {
				_ = os.Remove(f)
			}
		}
	}
	return nil
}

func (o *Orchestrator) reconcileMeshPeersLocked(localSrv servers.Server, active map[string]servers.Server) error {
	desired := ComputeDesiredPeers(localSrv, active, o.cfg.DefaultPort)

	currentPeers, err := o.engine.Store().ListPeers(true)
	if err != nil {
		return err
	}
	curByName := make(map[string]kvsync.PeerConfig)
	for _, p := range currentPeers {
		curByName[p.Name] = p
	}

	for name, want := range desired {
		cur, exists := curByName[name]
		if !exists || cur.Host != want.Host || cur.Port != want.Port || !cur.Enabled || cur.Scheme != want.Scheme {
			if err := o.engine.UpsertAndSyncPeer(want); err != nil {
				return err
			}
		}
	}

	for name := range curByName {
		if strings.HasPrefix(name, "peer-") {
			if _, ok := desired[name]; !ok {
				_ = o.engine.RemovePeer(name)
			}
		}
	}
	return nil
}

// ComputeDesiredPeers implementa exatamente as regras de topologia por role de kvmesh.md seção 3.
func ComputeDesiredPeers(localSrv servers.Server, active map[string]servers.Server, defaultPort int) map[string]kvsync.PeerConfig {
	desired := make(map[string]kvsync.PeerConfig)
	if localSrv.ID < 1 || localSrv.Status != "on" {
		return desired
	}
	if defaultPort <= 0 {
		defaultPort = servers.DefaultKVSyncPort
	}

	var cores, edges []servers.Server
	for _, s := range active {
		if s.SRVID == localSrv.SRVID || !servers.IsEligible(s, active) {
			continue
		}
		if len(servers.ResolveEndpoints(s.Address, defaultPort)) == 0 {
			continue
		}
		switch s.Role {
		case "core":
			cores = append(cores, s)
		case "edge":
			edges = append(edges, s)
		}
	}

	addPeer := func(s servers.Server) {
		eps := servers.ResolveEndpoints(s.Address, defaultPort)
		if len(eps) == 0 {
			return
		}
		desired["peer-"+s.SRVID] = kvsync.PeerConfig{
			Name:       "peer-" + s.SRVID,
			Scheme:     "http",
			Host:       s.Address, // preserva CSV completa para failover em kvsync/peer.go
			Port:       eps[0].Port,
			Enabled:    true,
			Workspaces: []string{"*"},
		}
	}

	switch localSrv.Role {
	case "core":
		// Full-mesh entre cores iniciando apenas quando meu_srvid < remote_srvid
		for _, c := range cores {
			if localSrv.SRVID < c.SRVID {
				addPeer(c)
			}
		}
	case "edge":
		// Edge inicia conexões apenas contra cores
		for _, c := range cores {
			addPeer(c)
		}
	default: // satellite
		rankFn := func(list []servers.Server) {
			sort.Slice(list, func(i, j int) bool {
				hi := stablePairHash(localSrv.SRVID, list[i].SRVID)
				hj := stablePairHash(localSrv.SRVID, list[j].SRVID)
				if hi != hj {
					return hi < hj
				}
				return list[i].SRVID < list[j].SRVID
			})
		}
		rankFn(edges)
		rankFn(cores)
		count := 0
		for _, e := range edges {
			if count >= 5 {
				break
			}
			addPeer(e)
			count++
		}
		// Fallback obrigatório para cores até completar 5 conexões
		for _, c := range cores {
			if count >= 5 {
				break
			}
			addPeer(c)
			count++
		}
	}

	return desired
}

func stablePairHash(a, b string) string {
	sum := sha256.Sum256([]byte(a + ":" + b))
	return hex.EncodeToString(sum[:])
}

func writeIfChanged(path string, dirPerm, filePerm os.FileMode, content []byte) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		if st, sErr := os.Stat(path); sErr == nil && st.Mode().Perm() == filePerm {
			return
		}
	}
	_ = ini.WriteFileAtomic(path, dirPerm, filePerm, content)
}

func decodeServerFromKeyItem(it kvsync.KeyItem) (servers.Server, bool) {
	var env kvsync.Envelope
	if err := json.Unmarshal(it.Envelope, &env); err != nil {
		return servers.Server{}, false
	}
	var rawSrv servers.Server
	if err := json.Unmarshal(env.Payload.Value, &rawSrv); err != nil {
		return servers.Server{}, false
	}
	srvid := strings.TrimPrefix(it.Key, "servers/")
	rawSrv.SRVID = srvid
	if id, ok := servers.ParseSRVID(srvid); ok {
		rawSrv.ID = id
	}
	norm, err := servers.NormalizeFromStruct(rawSrv, nil)
	if err != nil || norm.CRID == "" {
		return servers.Server{}, false
	}
	return norm, true
}

func decodeVLinkFromKeyItem(it kvsync.KeyItem, name string) (vlinks.VLink, bool) {
	var env kvsync.Envelope
	if err := json.Unmarshal(it.Envelope, &env); err != nil {
		return vlinks.VLink{}, false
	}
	var vl vlinks.VLink
	if err := json.Unmarshal(env.Payload.Value, &vl); err != nil {
		return vlinks.VLink{}, false
	}
	vl.Name = name
	norm, err := vlinks.ParseVLink("kvsync:"+name, name, vlinks.FormatINI(vl), false, nil)
	if err != nil {
		return vlinks.VLink{}, false
	}
	return norm, true
}

func decodeTunnelFromKeyItem(it kvsync.KeyItem, name string) (tunnels.Tunnel, bool) {
	var env kvsync.Envelope
	if err := json.Unmarshal(it.Envelope, &env); err != nil {
		return tunnels.Tunnel{}, false
	}
	tun := tunnels.Tunnel{
		OSPFv2: true,
		OSPFv3: true,
		BGP:    false,
	}
	if err := json.Unmarshal(env.Payload.Value, &tun); err != nil {
		return tunnels.Tunnel{}, false
	}
	tun.Name = name
	if _, _, _, _, _, _, err := tunnels.ParseTunnelName(name); err != nil {
		return tunnels.Tunnel{}, false
	}
	norm, err := tunnels.ParseTunnel("kvsync:"+name, name, tunnels.FormatINI(tun), false, nil)
	if err != nil {
		return tunnels.Tunnel{}, false
	}
	return norm, true
}

func pushSingleEnvelopeHTTP(ctx context.Context, client *http.Client, baseHTTP, ws string, env kvsync.Envelope, agentUUID string) error {
	relayed := env
	relayed.From = agentUUID
	body, _ := json.Marshal(map[string]any{"envelopes": []kvsync.Envelope{relayed}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/v1/ws/%s/log", baseHTTP, ws), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("seed POST /log status %d", resp.StatusCode)
	}
	return nil
}

func fetchSeedServerKey(ctx context.Context, client *http.Client, baseHTTP, ws, srvid string) (servers.Server, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/v1/ws/%s/keys/servers/%s", baseHTTP, ws, srvid), nil)
	if err != nil {
		return servers.Server{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return servers.Server{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return servers.Server{}, fmt.Errorf("status %d", resp.StatusCode)
	}
	var env kvsync.Envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return servers.Server{}, err
	}
	var srv servers.Server
	if err := json.Unmarshal(env.Payload.Value, &srv); err != nil {
		return servers.Server{}, err
	}
	return srv, nil
}

// IsLoopbackRemote verifica se r.RemoteAddr vem de 127.0.0.1 ou ::1 (para rotas administrativas locais).
func IsLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
