package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	lhident "github.com/patrickbrandao/go-loghub-ident"
	"github.com/patrickbrandao/go-loghub-uuidv7"

	"github.com/patrickbrandao/railapp/pkg/ini"
	"github.com/patrickbrandao/railapp/pkg/ospf"
)

func main() {
	// 1. Inicializa a identidade LogHub uma única vez antes de qualquer goroutine (go-standard.md §3.1).
	lhident.Initialize()

	etcDefault := os.Getenv("RAILAPP_ETC")
	if etcDefault == "" {
		etcDefault = "/etc/railapp"
	}
	midDefault := os.Getenv("MACHINE_ID_FILE")
	if midDefault == "" {
		midDefault = "/etc/machine-id"
	}
	stateDefault := os.Getenv("RAILAPP_OSPF_STATE")
	if stateDefault == "" {
		stateDefault = ospf.DefaultStatePath
	}

	etcDir := flag.String("etc", etcDefault, "RailApp configuration directory")
	machineIDFile := flag.String("machine-id", midDefault, "Path to /etc/machine-id")
	statePath := flag.String("state", stateDefault, "Runtime OSPF state JSON output path")
	interval := flag.Duration("interval", 5*time.Second, "Manifest reconciliation polling interval")
	flag.Parse()

	// Validação estrita direta de /etc/machine-id sem aceitar fallback em $DATADIR/machine_id (go-standard.md §3.2).
	crid, err := ini.ReadStrictMachineID(*machineIDFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "railapp-ospf: critical error: %v\n", err)
		os.Exit(1)
	}
	// Presença obrigatória de /etc/gps-location com posição válida (servers.md 3.1.1).
	gps, err := ini.ReadStrictGPSLocation("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "railapp-ospf: critical error: %v\n", err)
		os.Exit(1)
	}

	logf := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "[railapp-ospf] "+format+"\n", args...)
	}

	now := time.Now().UTC()
	bootEventID := ini.Gen.GenerateAt(uuidv7.Level3, now).String()
	logf("boot agent=%s agent_uuid=%s crid=%s gps=%s workspace=%s hostname=%s etc=%s state=%s interval=%s event_uuid=%s",
		lhident.AgentName(), lhident.AgentUUID(), crid, gps, lhident.Workspace(), lhident.Hostname(), *etcDir, *statePath, *interval, bootEventID)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	daemon := ospf.NewDaemon(*etcDir, *machineIDFile, *statePath, logf)

	hupCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hupCh:
				logf("received SIGHUP: triggering immediate OSPF reconciliation")
				daemon.TriggerReconcile()
			}
		}
	}()

	daemon.Run(ctx, *interval)
}
