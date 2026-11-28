package kvsync

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/patrickbrandao/railapp/pkg/ini"
)

func TestStoreRulesDeduplicationAndStepLimit(t *testing.T) {
	st, err := OpenStore(":memory:", 1700000000)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	agentA := ini.NewUUIDv7()
	env, err := NewOriginEnvelope(agentA, "railapp", "servers/001", "kvsync.server", 1, 0, map[string]any{"id": 1})
	if err != nil {
		t.Fatalf("NewOriginEnvelope: %v", err)
	}
	raw, _ := json.Marshal(env)

	// 1ª gravação -> inserted
	out1 := st.IngestRaw(raw, "railapp")
	if out1.Result != ResultInserted || !out1.KeyUpdated {
		t.Fatalf("expected inserted+updated, got %+v", out1)
	}

	// Deduplicação exclusivamente por uuid (mesmo alterando step)
	envDup := env
	envDup.Step = 3
	rawDup, _ := json.Marshal(envDup)
	outDup := st.IngestRaw(rawDup, "railapp")
	if outDup.Result != ResultExists {
		t.Fatalf("expected exists, got %+v", outDup)
	}

	// step >= 32 recusado
	envStep := env
	envStep.UUID = ini.NewUUIDv7()
	envStep.Step = 32
	rawStep, _ := json.Marshal(envStep)
	outStep := st.IngestRaw(rawStep, "railapp")
	if outStep.Result != ResultRefused {
		t.Fatalf("expected refused on step=32, got %+v", outStep)
	}

	// workspace mismatch -> invalid
	outMis := st.IngestRaw(raw, "otherws")
	if outMis.Result != ResultInvalid || outMis.Reason != "workspace_mismatch" {
		t.Fatalf("expected workspace_mismatch, got %+v", outMis)
	}
}

func TestMultiNodeConvergenceAndSHA256Hash(t *testing.T) {
	dir := t.TempDir()

	makeNode := func(name string) (*Engine, *httptest.Server, string, int) {
		st, err := OpenStore(filepath.Join(dir, name+".db"), 0)
		if err != nil {
			t.Fatalf("OpenStore %s: %v", name, err)
		}
		eng := NewEngine(st, ini.NewUUIDv7(), "")
		srv := httptest.NewServer(eng.Handler())
		u, _ := url.Parse(srv.URL)
		h, pStr, _ := net.SplitHostPort(u.Host)
		p, _ := strconv.Atoi(pStr)
		return eng, srv, h, p
	}

	eng1, srv1, h1, p1 := makeNode("node1")
	defer srv1.Close()
	defer eng1.Close()
	defer eng1.Store().Close()

	eng2, srv2, h2, p2 := makeNode("node2")
	defer srv2.Close()
	defer eng2.Close()
	defer eng2.Store().Close()

	eng3, srv3, h3, p3 := makeNode("node3")
	defer srv3.Close()
	defer eng3.Close()
	defer eng3.Store().Close()

	// Pré-popula node1 com histórico múltiplo (2 versões da mesma chave + 1 deleção) antes de conectar!
	if _, _, err := eng1.PutLocal("railapp", "servers/001", "kvsync.server", 1, 0, map[string]any{"name": "v1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng1.PutLocal("railapp", "servers/001", "kvsync.server", 1, 0, map[string]any{"name": "v2"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng1.PutLocal("railapp", "temp/old", "kvsync", 1, 0, map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng1.DeleteLocal("railapp", "temp/old", "kvsync"); err != nil {
		t.Fatal(err)
	}

	// Topologia em cadeia/anel com ciclos: 1->2, 2->3, 3->1 (verifica corte de ciclos e convergência total)
	if err := eng1.UpsertAndSyncPeer(PeerConfig{Name: "n2", Scheme: "http", Host: h2, Port: p2, Enabled: true, Workspaces: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	if err := eng2.UpsertAndSyncPeer(PeerConfig{Name: "n3", Scheme: "http", Host: h3, Port: p3, Enabled: true, Workspaces: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	if err := eng3.UpsertAndSyncPeer(PeerConfig{Name: "n1", Scheme: "http", Host: h1, Port: p1, Enabled: true, Workspaces: []string{"*"}}); err != nil {
		t.Fatal(err)
	}

	// Escreve via API HTTP em node3 e node2 com o stream já aberto
	putHTTP := func(baseURL, key string, val any) {
		b, _ := json.Marshal(map[string]any{"status": 1, "type": "kvsync.vlink", "value": val})
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/v1/ws/railapp/keys/"+key, bytes.NewReader(b))
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("PUT %s failed: %v status=%v", key, err, resp)
		}
		resp.Body.Close()
	}
	putHTTP(srv2.URL, "vlinks/002/eth0-v4", map[string]any{"local": "198.18.2.78/28"})
	putHTTP(srv3.URL, "tunnels/wge-001a-002a", map[string]any{"mtu": 1440})

	// Aguarda convergência dos hashes SHA-256 nos 3 nós
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		hr1, _ := eng1.Store().ComputeHash("railapp", 0, nil, "", "")
		hr2, _ := eng2.Store().ComputeHash("railapp", 0, nil, "", "")
		hr3, _ := eng3.Store().ComputeHash("railapp", 0, nil, "", "")
		if hr1.Count == 6 && hr1.Hash == hr2.Hash && hr2.Hash == hr3.Hash {
			// Confere também via rota HTTP GET /v1/ws/railapp/hash
			resp, err := http.Get(srv3.URL + "/v1/ws/railapp/hash")
			if err != nil {
				t.Fatal(err)
			}
			var httpHash HashResponse
			_ = json.NewDecoder(resp.Body).Decode(&httpHash)
			resp.Body.Close()
			if httpHash.Hash != hr1.Hash {
				t.Fatalf("HTTP hash %s != store hash %s", httpHash.Hash, hr1.Hash)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}

	hr1, _ := eng1.Store().ComputeHash("railapp", 0, nil, "", "")
	hr2, _ := eng2.Store().ComputeHash("railapp", 0, nil, "", "")
	hr3, _ := eng3.Store().ComputeHash("railapp", 0, nil, "", "")
	t.Fatalf("nodes did not converge:\n  n1: count=%d hash=%s\n  n2: count=%d hash=%s\n  n3: count=%d hash=%s",
		hr1.Count, hr1.Hash, hr2.Count, hr2.Hash, hr3.Count, hr3.Hash)
}
