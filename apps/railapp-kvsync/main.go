package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	lhident "github.com/patrickbrandao/go-loghub-ident"
	"github.com/patrickbrandao/go-loghub-uuidv7"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/kvmesh"
	"github.com/patrickbrandao/railapp/pkg/kvsync"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/tunnels"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

func main() {
	// 1. Inicializa a identidade LogHub uma única vez antes de qualquer goroutine (go-standard.md 3.1).
	lhident.Initialize()

	listenDefault := os.Getenv("LISTEN_ADDR")
	if listenDefault == "" {
		listenDefault = ":48100"
	}
	etcDefault := os.Getenv("RAILAPP_ETC")
	if etcDefault == "" {
		etcDefault = "/etc/railapp"
	}
	midDefault := os.Getenv("MACHINE_ID_FILE")
	if midDefault == "" {
		midDefault = "/etc/machine-id"
	}

	listenAddr := flag.String("listen", listenDefault, "HTTP/WebSocket listen address")
	etcDir := flag.String("etc", etcDefault, "RailApp configuration directory")
	machineIDFile := flag.String("machine-id", midDefault, "Path to /etc/machine-id")
	autoMeshFlag := flag.Bool("automesh", envBool("RAILAPP_AUTOMESH"), "Enable automatic auto-mesh planner on lowest core")
	flag.Parse()

	// Validação estrita direta de /etc/machine-id sem aceitar fallback em $DATADIR/machine_id (go-standard.md 3.2).
	crid, err := ini.ReadStrictMachineID(*machineIDFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "railapp-kvsync: critical error: %v\n", err)
		os.Exit(1)
	}

	workspace := lhident.Workspace()
	if workspace == "" || workspace == "default" {
		workspace = "railapp"
	}
	dbPath := filepath.Join(lhident.DataDir(), "kvsync.db")
	authToken := strings.TrimSpace(os.Getenv("KVSYNC_TOKEN"))

	now := time.Now().UTC()
	bootEventID := ini.Gen.GenerateAt(uuidv7.Level3, now).String()
	logf := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "[railapp-kvsync] "+format+"\n", args...)
	}

	logf("boot agent=%s agent_uuid=%s crid=%s workspace=%s hostname=%s listen=%s db=%s event_uuid=%s",
		lhident.AgentName(), lhident.AgentUUID(), crid, workspace, lhident.Hostname(), *listenAddr, dbPath, bootEventID)

	store, err := kvsync.OpenStore(dbPath, 0)
	if err != nil {
		logf("failed to open sqlite store: %v", err)
		os.Exit(1)
	}
	defer store.Close()
	_ = store.EnsureWorkspace(workspace)

	engine := kvsync.NewEngine(store, lhident.AgentUUID(), authToken)
	defer engine.Close()

	orch := kvmesh.NewOrchestrator(kvmesh.Config{
		Workspace:     workspace,
		EtcDir:        *etcDir,
		MachineIDPath: *machineIDFile,
		DefaultPort:   servers.DefaultKVSyncPort,
		AutoMesh:      *autoMeshFlag,
		Logf:          logf,
	}, engine)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Suporte opcional a bootstrap ou join automático via variáveis de ambiente
	if envBool("RAILAPP_BOOTSTRAP") {
		if srv, bErr := orch.BootstrapLocal(lhident.Hostname()); bErr != nil {
			logf("RAILAPP_BOOTSTRAP notice: %v", bErr)
		} else {
			logf("bootstrapped founder server srvid=%s lo4=%s lo6=%s", srv.SRVID, srv.Lo4, srv.Lo6)
		}
	} else if seed := strings.TrimSpace(os.Getenv("RAILAPP_SEED")); seed != "" {
		localSrv, _ := servers.LoadLocalServer(filepath.Join(*etcDir, "server.ini"), *machineIDFile, false, nil)
		if localSrv.ID == 0 {
			go func() {
				joinCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				defer cancel()
				if srv, jErr := orch.JoinViaSeed(joinCtx, seed, lhident.Hostname()); jErr != nil {
					logf("RAILAPP_SEED join failed: %v", jErr)
				} else {
					logf("joined mesh as srvid=%s lo4=%s lo6=%s", srv.SRVID, srv.Lo4, srv.Lo6)
				}
			}()
		}
	}

	if err := engine.StartPeerLoops(); err != nil {
		logf("StartPeerLoops warning: %v", err)
	}
	go orch.Run(ctx)

	// SIGHUP dispara releitura imediata dos manifestos locais (/etc/railapp/)
	hupCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hupCh:
				logf("received SIGHUP: triggering immediate manifest reconciliation")
				orch.TriggerReconcile()
			}
		}
	}()

	mux := http.NewServeMux()
	kvsyncHandler := engine.Handler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/railapp/") {
			handleLocalAdmin(w, r, ctx, orch, engine, workspace, *etcDir, *machineIDFile)
			return
		}
		kvsyncHandler.ServeHTTP(w, r)
	})

	httpSrv := &http.Server{
		Addr:              *listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logf("listening on %s", *listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logf("shutting down gracefully...")
	case serveErr := <-errCh:
		logf("HTTP server error: %v", serveErr)
		os.Exit(1)
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	engine.Close()
}

func handleLocalAdmin(
	w http.ResponseWriter,
	r *http.Request,
	rootCtx context.Context,
	orch *kvmesh.Orchestrator,
	engine *kvsync.Engine,
	workspace, etcDir, machineIDFile string,
) {
	if !kvmesh.IsLoopbackRemote(r.RemoteAddr) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"forbidden","message":"admin endpoints require loopback origin"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	switch r.URL.Path {
	case "/v1/railapp/init":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		srv, err := orch.BootstrapLocal(lhident.Hostname())
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bootstrap_failed", "message": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "bootstrapped", "server": srv})

	case "/v1/railapp/join":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		var req struct {
			Seed string `json:"seed"`
		}
		_ = json.Unmarshal(body, &req)
		joinCtx, cancel := context.WithTimeout(rootCtx, 60*time.Second)
		defer cancel()
		srv, err := orch.JoinViaSeed(joinCtx, req.Seed, lhident.Hostname())
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "join_failed", "message": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "joined", "server": srv})

	case "/v1/railapp/reconcile":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := orch.ReconcileOnce(); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "reconcile_failed", "message": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "ok"})

	case "/v1/railapp/mesh-plan":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		apply := r.URL.Query().Get("apply") == "1"
		planned, err := orch.PlanMesh(apply)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "plan_failed", "message": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"applied": apply,
			"count":   len(planned),
			"tunnels": planned,
		})

	case "/v1/railapp/status":
		localSrv, _ := servers.LoadLocalServer(filepath.Join(etcDir, "server.ini"), machineIDFile, false, nil)
		inv, _ := servers.LoadServersDir(filepath.Join(etcDir, "servers"), nil)
		vls, _ := vlinks.LoadVLinksDir(filepath.Join(etcDir, "vlinks"), false, nil)
		tuns, _ := tunnels.LoadTunnelsDir(filepath.Join(etcDir, "tunnels"), false, nil)
		wsInfo, _ := engine.Store().GetWorkspace(workspace)
		hashInfo, _ := engine.Store().ComputeHash(workspace, 0, nil, "", "")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agent_uuid":     engine.AgentUUID(),
			"workspace":      wsInfo,
			"hash":           hashInfo,
			"active_streams": engine.ActiveStreamCount(),
			"peers_runtime":  engine.PeerStatuses(),
			"local_server":   localSrv,
			"servers_count":  len(inv),
			"vlinks_count":   len(vls),
			"tunnels_count":  len(tuns),
		})

	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
	}
}

func envBool(k string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}
