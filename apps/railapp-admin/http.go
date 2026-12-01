package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/patrickbrandao/railapp/pkg/admin"
	"github.com/patrickbrandao/railapp/pkg/ospf"
	"github.com/patrickbrandao/railapp/pkg/servers"
	"github.com/patrickbrandao/railapp/pkg/vlinks"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 16384,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

func newHTTPHandler(svc *admin.Service, webDir string, logf func(string, ...any)) http.Handler {
	mux := http.NewServeMux()

	// API v1
	mux.HandleFunc("/api/v1/overview", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		ov, err := svc.Overview(r.Context())
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ov)
	})

	mux.HandleFunc("/api/v1/servers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		list, err := svc.ListServers(r.Context())
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": list})
	})

	mux.HandleFunc("/api/v1/servers/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/servers/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeErrJSON(w, http.StatusBadRequest, "missing srvid")
			return
		}
		srvid := parts[0]

		// PUT /api/v1/servers/{srvid}/ospf
		if len(parts) == 2 && parts[1] == "ospf" {
			if r.Method != http.MethodPut {
				writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			cfg := ospf.DefaultConfig()
			if err := decodeJSONBody(r, &cfg); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			norm, ver, err := svc.PutOSPFConfig(r.Context(), srvid, cfg)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "ospf_config": norm})
			return
		}

		// PUT /api/v1/servers/{srvid}
		if len(parts) == 1 && r.Method == http.MethodPut {
			var patch servers.Server
			if err := decodeJSONBody(r, &patch); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			updated, ver, err := svc.UpdateServer(r.Context(), srvid, patch)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "server": updated})
			return
		}

		writeErrJSON(w, http.StatusNotFound, "not_found")
	})

	mux.HandleFunc("/api/v1/vlinks", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		items, err := svc.ListVLinks(r.Context(), r.URL.Query().Get("srvid"))
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("/api/v1/vlinks/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/vlinks/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			writeErrJSON(w, http.StatusBadRequest, "expected /api/v1/vlinks/{srvid}/{name}")
			return
		}
		srvid, name := parts[0], parts[1]
		switch r.Method {
		case http.MethodPut:
			var vl vlinks.VLink
			if err := decodeJSONBody(r, &vl); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			saved, ver, err := svc.PutVLink(r.Context(), srvid, name, vl)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "vlink": saved})
		case http.MethodDelete:
			ver, err := svc.DeleteVLink(r.Context(), srvid, name)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "deleted": true})
		default:
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	})

	mux.HandleFunc("/api/v1/tunnels", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		items, err := svc.ListTunnels(r.Context())
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("/api/v1/tunnels/plan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		apply := r.URL.Query().Get("apply") == "1" || r.URL.Query().Get("apply") == "true"
		raw, err := svc.PlanMesh(r.Context(), apply)
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	mux.HandleFunc("/api/v1/tunnels/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/tunnels/")
		if name == "" || strings.Contains(name, "/") {
			writeErrJSON(w, http.StatusBadRequest, "invalid tunnel name")
			return
		}
		switch r.Method {
		case http.MethodPut:
			var patch map[string]any
			if err := decodeJSONBody(r, &patch); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			saved, ver, err := svc.UpdateTunnel(r.Context(), name, patch)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "tunnel": saved})
		case http.MethodDelete:
			ver, err := svc.DeleteTunnel(r.Context(), name)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "deleted": true})
		default:
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	})

	mux.HandleFunc("/api/v1/topology", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		snap, err := svc.Topology(r.Context())
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
	})

	mux.HandleFunc("/api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		q := r.URL.Query()
		limit := 200
		if lStr := q.Get("limit"); lStr != "" {
			if n, err := strconv.Atoi(lStr); err == nil && n > 0 && n <= 2000 {
				limit = n
			}
		}
		events, err := svc.ListEvents(r.Context(), admin.EventQuery{
			Key:    q.Get("key"),
			Prefix: q.Get("prefix"),
			Last:   q.Get("last"),
			Limit:  limit,
			Desc:   q.Get("desc") != "0",
			After:  q.Get("after"),
		})
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": events})
	})

	mux.HandleFunc("/api/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		conn, err := wsUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		ch, unsub := svc.Subscribe()
		defer unsub()

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()

		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()

		for {
			select {
			case <-done:
				return
			case <-r.Context().Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				_ = conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
				if err := conn.WriteJSON(ev); err != nil {
					return
				}
			case <-ping.C:
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			}
		}
	})

	mux.HandleFunc("/api/v1/commands", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			limit := 100
			if lStr := r.URL.Query().Get("limit"); lStr != "" {
				if n, err := strconv.Atoi(lStr); err == nil && n > 0 {
					limit = n
				}
			}
			items, err := svc.ListCommands(r.Context(), limit)
			if err != nil {
				writeErrJSON(w, http.StatusBadGateway, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items})

		case http.MethodPost:
			var req struct {
				Target string            `json:"target"`
				Action string            `json:"action"`
				Params map[string]string `json:"params"`
				WaitMS int               `json:"wait_ms"`
			}
			if err := decodeJSONBody(r, &req); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			if req.Target == "" || req.Action == "" {
				writeErrJSON(w, http.StatusBadRequest, "target and action are required")
				return
			}
			wait := 6 * time.Second
			if req.WaitMS > 0 && req.WaitMS <= 30000 {
				wait = time.Duration(req.WaitMS) * time.Millisecond
			}
			records, err := svc.ExecCommand(r.Context(), req.Target, req.Action, req.Params, "web-console", wait)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": records})

		default:
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	})

	mux.HandleFunc("/api/v1/kv/keys", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		items, err := svc.ListKeys(r.Context(), r.URL.Query().Get("prefix"), r.URL.Query().Get("deleted") == "1")
		if err != nil {
			writeErrJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("/api/v1/kv/key/", func(w http.ResponseWriter, r *http.Request) {
		rawKey := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/kv/key/")
		key, err := url.PathUnescape(rawKey)
		if err != nil || key == "" {
			writeErrJSON(w, http.StatusBadRequest, "invalid key")
			return
		}
		switch r.Method {
		case http.MethodGet:
			env, ok, err := svc.GetKey(r.Context(), key, r.URL.Query().Get("deleted") == "1")
			if err != nil {
				writeErrJSON(w, http.StatusBadGateway, err.Error())
				return
			}
			if !ok {
				writeErrJSON(w, http.StatusNotFound, "key not found")
				return
			}
			writeJSON(w, http.StatusOK, env)
		case http.MethodPut:
			var body struct {
				Type   string          `json:"type"`
				Status *int            `json:"status"`
				Value  json.RawMessage `json:"value"`
			}
			if err := decodeJSONBody(r, &body); err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			st := 1
			if body.Status != nil {
				st = *body.Status
			}
			ver, err := svc.PutKey(r.Context(), key, body.Type, st, body.Value)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver})
		case http.MethodDelete:
			ver, err := svc.DeleteKey(r.Context(), key)
			if err != nil {
				writeErrJSON(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"version": ver, "deleted": true})
		default:
			writeErrJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	})

	// Static Web Assets (/usr/share/railapp-admin) com fallback SPA para index.html
	mux.HandleFunc("/", serveWebAssets(webDir, logf))

	return mux
}

func serveWebAssets(webDir string, logf func(string, ...any)) http.HandlerFunc {
	absWebDir, _ := filepath.Abs(webDir)
	fs := http.FileServer(http.Dir(absWebDir))

	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErrJSON(w, http.StatusNotFound, "api_route_not_found")
			return
		}
		clean := filepath.Clean("/" + r.URL.Path)
		target := filepath.Join(absWebDir, clean)
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			fs.ServeHTTP(w, r)
			return
		}
		indexPath := filepath.Join(absWebDir, "index.html")
		if _, err := os.Stat(indexPath); err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("railapp-admin web assets not found in " + absWebDir + "\n"))
			if logf != nil {
				logf("missing web index.html in %s", absWebDir)
			}
			return
		}
		http.ServeFile(w, r, indexPath)
	}
}

func decodeJSONBody(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErrJSON(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
