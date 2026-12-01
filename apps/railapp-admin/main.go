package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	lhident "github.com/patrickbrandao/go-loghub-ident"
	"github.com/patrickbrandao/go-loghub-uuidv7"

	"github.com/patrickbrandao/railapp/pkg/admin"
	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/servers"
)

const (
	DefaultListenAddr = "127.0.0.1:48180"
	DefaultWebDir     = "/usr/share/railapp-admin"
	DefaultKVSyncAPI  = "http://127.0.0.1:48100"
)

func prepareEnvDefaults() {
	if os.Getenv("WORKSPACE") == "" {
		_ = os.Setenv("WORKSPACE", "railapp")
	}
	if os.Getenv("AGENT_NAME") == "" {
		_ = os.Setenv("AGENT_NAME", "railapp-admin")
	}
	if os.Getenv("DATADIR") == "" {
		candidates := []string{"/var/lib/railapp/admin", filepath.Join(os.TempDir(), "railapp-admin")}
		for _, dir := range candidates {
			if err := os.MkdirAll(dir, 0o755); err == nil {
				_ = os.Setenv("DATADIR", dir)
				break
			}
		}
	}
}

func main() {
	prepareEnvDefaults()
	// 1. Inicializa a identidade LogHub uma única vez antes de qualquer goroutine (go-standard.md §3.1).
	lhident.Initialize()

	kvAPI := strings.TrimSpace(os.Getenv("RAILAPP_API"))
	if kvAPI == "" {
		kvAPI = DefaultKVSyncAPI
	}
	kvToken := strings.TrimSpace(os.Getenv("KVSYNC_TOKEN"))
	workspace := lhident.Workspace()
	if workspace == "" || workspace == "default" {
		workspace = "railapp"
	}

	// Sem argumentos ou com flags iniciando por '-' (ex.: --listen) inicia o servidor web/API.
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-") {
		if err := runServe(os.Args[1:], kvAPI, kvToken, workspace); err != nil {
			fmt.Fprintf(os.Stderr, "railapp-admin: %v\n", err)
			os.Exit(1)
		}
		return
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	if cmd == "serve" {
		if err := runServe(args, kvAPI, kvToken, workspace); err != nil {
			fmt.Fprintf(os.Stderr, "railapp-admin serve: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		printUsage()
		return
	}

	svc := admin.NewService(admin.Config{
		KVSyncAPI:   kvAPI,
		KVSyncToken: kvToken,
		Workspace:   workspace,
		AgentUUID:   lhident.AgentUUID(),
	})

	if err := runCLI(cmd, args, svc); err != nil {
		fmt.Fprintf(os.Stderr, "railapp-admin %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func runServe(args []string, kvAPIDef, kvToken, workspace string) error {
	listenDef := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if listenDef == "" {
		listenDef = DefaultListenAddr
	}
	webDirDef := strings.TrimSpace(os.Getenv("RAILAPP_ADMIN_WEB_DIR"))
	if webDirDef == "" {
		webDirDef = DefaultWebDir
	}

	etcDef := strings.TrimSpace(os.Getenv("RAILAPP_ETC"))
	if etcDef == "" {
		etcDef = "/etc/railapp"
	}
	midDef := strings.TrimSpace(os.Getenv("MACHINE_ID_FILE"))
	if midDef == "" {
		midDef = "/etc/machine-id"
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listenAddr := fs.String("listen", listenDef, "HTTP listen address(es) CSV (default binds localhost + server lo4/lo6 on port 48180)")
	webDir := fs.String("web-dir", webDirDef, "Directory containing built web assets")
	kvAPI := fs.String("kvsync", kvAPIDef, "Local railapp-kvsync HTTP API base URL")
	etcDir := fs.String("etc", etcDef, "RailApp configuration directory")
	machineIDFile := fs.String("machine-id", midDef, "Path to /etc/machine-id")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logf := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "[railapp-admin] "+format+"\n", a...)
	}

	// Presença obrigatória de /etc/gps-location com posição válida (servers.md 3.1.1).
	if _, err := ini.ReadStrictGPSLocation(""); err != nil {
		return err
	}

	bootEventID := ini.Gen.GenerateAt(uuidv7.Level3, time.Now().UTC()).String()
	logf("boot agent=%s agent_uuid=%s workspace=%s hostname=%s listen=%s web_dir=%s kvsync=%s event_uuid=%s",
		lhident.AgentName(), lhident.AgentUUID(), workspace, lhident.Hostname(), *listenAddr, *webDir, *kvAPI, bootEventID)

	svc := admin.NewService(admin.Config{
		KVSyncAPI:   *kvAPI,
		KVSyncToken: kvToken,
		Workspace:   workspace,
		AgentUUID:   lhident.AgentUUID(),
		Logf:        logf,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go svc.RunEventStream(ctx)

	handler := newHTTPHandler(svc, *webDir, logf)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Resolve endereços obrigatórios (localhost ou CSV customizado) e opcionais (lo4/lo6 do servidor).
	primaryAddrs, bindNodeLoopbacks, port := resolveListenTargets(*listenAddr)
	errCh := make(chan error, len(primaryAddrs)+4)

	var boundMu sync.Mutex
	boundAddrs := make(map[string]bool)

	startListener := func(network, addr string, required bool) bool {
		boundMu.Lock()
		if boundAddrs[addr] {
			boundMu.Unlock()
			return true
		}
		boundMu.Unlock()

		ln, err := net.Listen(network, addr)
		if err != nil {
			if required {
				errCh <- fmt.Errorf("listen %s (%s): %w", addr, network, err)
			}
			return false
		}
		boundMu.Lock()
		boundAddrs[addr] = true
		boundMu.Unlock()

		logf("listening on http://%s (web assets: %s)", addr, *webDir)
		go func() {
			if sErr := httpSrv.Serve(ln); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
				errCh <- fmt.Errorf("serve %s: %w", addr, sErr)
			}
		}()
		return true
	}

	for _, addr := range primaryAddrs {
		startListener("tcp", addr, true)
	}

	if bindNodeLoopbacks {
		// Tenta também [::1]:<port> e as loopbacks únicas do servidor (lo4 / lo6) imediatamente e em background
		// caso o railapp-netd ainda esteja provisionando lo4/lo6 no boot ou o servidor ainda faça join.
		bindExtraLoopbacks := func() bool {
			_ = startListener("tcp6", net.JoinHostPort("::1", port), false)
			srv, err := servers.LoadLocalServer(filepath.Join(*etcDir, "server.ini"), *machineIDFile, false, nil)
			if err != nil || srv.Lo4 == "" {
				return false
			}
			ok4 := startListener("tcp4", net.JoinHostPort(srv.Lo4, port), false)
			ok6 := true
			if srv.Lo6 != "" {
				ok6 = startListener("tcp6", net.JoinHostPort(srv.Lo6, port), false)
			}
			return ok4 && ok6
		}
		if !bindExtraLoopbacks() {
			go func() {
				ticker := time.NewTicker(5 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						if bindExtraLoopbacks() {
							return
						}
					}
				}
			}()
		}
	}

	select {
	case <-ctx.Done():
		logf("shutting down gracefully...")
	case err := <-errCh:
		return err
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutCtx)
}

func resolveListenTargets(listenRaw string) (primary []string, bindNodeLoopbacks bool, port string) {
	port = "48180"
	raw := strings.TrimSpace(listenRaw)
	if raw == "" || raw == "auto" {
		return []string{"127.0.0.1:48180"}, true, "48180"
	}
	parts := strings.Split(raw, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			primary = append(primary, p)
		}
	}
	if len(primary) == 1 {
		if h, p, err := net.SplitHostPort(primary[0]); err == nil {
			if p != "" {
				port = p
			}
			if h == "127.0.0.1" || h == "localhost" || h == "::1" {
				bindNodeLoopbacks = true
			}
		}
	}
	return primary, bindNodeLoopbacks, port
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `Usage: railapp-admin [command] [options]

Server Mode (default when invoked without subcommand):
  serve [--listen 127.0.0.1:48180] [--web-dir /usr/share/railapp-admin] [--kvsync http://127.0.0.1:48100]

CLI Commands:
  overview [--json]                             Cluster summary (servers, tunnels, vlinks, kvsync hash, latency)
  servers list [--json]                         List all servers with runtime telemetry and daemon status
  servers set <srvid> [--status on|off] [--role core|edge|satellite] [--name ...] [--address ...] [--description ...] [--asn N]
  vlinks list [--srvid <id>] [--json]           List vlinks across the mesh
  vlinks delete <srvid> <name>                  Delete a vlink remotely via kvsync
  tunnels list [--json]                         List all tunnels with OSPF costs and RTT
  tunnels set <name> [--status on|off] [--ospfv2 true|false] [--ospfv3 true|false] [--bgp true|false] [--mtu N]
  tunnels delete <name>                         Delete a tunnel remotely via kvsync
  tunnels plan [--apply]                        Run auto-mesh tunnel planner
  ospf set <srvid> [--overload true|false] [--bfd true|false] [--ospfv2 true|false] [--ospfv3 true|false] [--mss-clamp true|false]
  topology [--from <srvid>] [--matrix] [--json] Show OSPF shortest-path costs and hops from a server to all others
  events [--key <k>] [--prefix <p>] [--last <dur>] [--limit N] [--follow] [--json]
                                                Inspect kvsync event log and stream live events
  exec <srvid|all> <action> [k=v ...] [--wait 8s] [--json]
                                                Execute remote command (reconcile, discover-vlinks, mesh-plan,
                                                ospf-overload, service-restart, service-reload)
  commands [--limit N] [--json]                 List recent remote commands and results
  kv keys [--prefix <p>] [--deleted] [--json]   List raw kvsync keys
  kv get <key>                                  Fetch raw kvsync envelope for a key
  kv delete <key>                               Delete a kvsync key
`)
}
