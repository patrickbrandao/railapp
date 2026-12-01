package servers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeLoopbacksSpecExamples(t *testing.T) {
	cases := []struct {
		id    int
		srvid string
		lo4   string
		lo6   string
	}{
		{0, "", "", ""},
		{1, "001", "169.254.252.1", "fd00:169:254:255::1"},
		{10, "010", "169.254.252.10", "fd00:169:254:255::a"},
		{42, "042", "169.254.252.42", "fd00:169:254:255::2a"},
		{255, "255", "169.254.252.255", "fd00:169:254:255::ff"},
		{256, "256", "169.254.253.0", "fd00:169:254:255::100"},
		{512, "512", "169.254.254.0", "fd00:169:254:255::200"},
		{999, "999", "169.254.255.231", "fd00:169:254:255::3e7"},
	}
	for _, tc := range cases {
		if got := FormatSRVID(tc.id); got != tc.srvid {
			t.Fatalf("id=%d: expected srvid %q, got %q", tc.id, tc.srvid, got)
		}
		lo4, lo6 := ComputeLoopbacks(tc.id)
		if lo4 != tc.lo4 || lo6 != tc.lo6 {
			t.Fatalf("id=%d: expected (%s, %s), got (%s, %s)", tc.id, tc.lo4, tc.lo6, lo4, lo6)
		}
	}
}

func TestLoadLocalServerAntiCloningAndStrictJSON(t *testing.T) {
	dir := t.TempDir()
	midPath := filepath.Join(dir, "machine-id")
	srvPath := filepath.Join(dir, "server.ini")

	_ = os.WriteFile(midPath, []byte("7a11c0de88994455aabbccddeeff0044\n"), 0o644)

	// /etc/gps-location é obrigatório: ausência aborta o carregamento
	gpsPath := filepath.Join(dir, "gps-location")
	t.Setenv("GPS_LOCATION_FILE", gpsPath)
	if _, err := LoadLocalServer(srvPath, midPath, false, nil); err == nil {
		t.Fatalf("expected error when gps-location is missing")
	}
	_ = os.WriteFile(gpsPath, []byte("-22.905560,-47.060830\n"), 0o644)
	// Simula VM clonada com crid antigo e id=2
	clonedINI := `uuid=019e9a05-2000-7111-8222-000000000002
crid=60c0ffeec0ffeec0ffeec0ffeec0ffee
id=2
srvid=002
role=satelite
name=srv-002
hostname=CLOUD02.example.net.
address=198.18.7.2, [2001:db8:0128::2]:48100, CLOUD02.example.net, invalid_@@, 198.18.7.2
asn=65535
gps=10.5,20.5
`
	_ = os.WriteFile(srvPath, []byte(clonedINI), 0o644)

	srv, err := LoadLocalServer(srvPath, midPath, true, nil)
	if err != nil {
		t.Fatalf("LoadLocalServer: %v", err)
	}
	if srv.ID != 0 || srv.SRVID != "" || srv.Lo4 != "" || srv.Lo6 != "" {
		t.Fatalf("expected cloned VM reset to id=0, got %+v", srv)
	}
	if srv.CRID != "7a11c0de88994455aabbccddeeff0044" {
		t.Fatalf("expected machine-id crid, got %s", srv.CRID)
	}
	if srv.Role != "satellite" {
		t.Fatalf("expected 'satelite' normalized to 'satellite', got %s", srv.Role)
	}
	if srv.Hostname != "cloud02.example.net" {
		t.Fatalf("expected normalized hostname, got %q", srv.Hostname)
	}
	if srv.Address != "198.18.7.2,[2001:db8:128::2]:48100,cloud02.example.net" {
		t.Fatalf("unexpected normalized address: %q", srv.Address)
	}
	if srv.ASN != 0 {
		t.Fatalf("reserved ASN 65535 must be rejected to 0, got %d", srv.ASN)
	}
	if srv.GPS != "-22.905560,-47.060830" {
		t.Fatalf("expected gps imposed from gps-location, got %q", srv.GPS)
	}
	if onDisk, _ := os.ReadFile(srvPath); !strings.Contains(string(onDisk), "gps=-22.905560,-47.060830\n") {
		t.Fatalf("expected server.ini persisted with local gps, got:\n%s", onDisk)
	}

	rawJSON, err := json.Marshal(srv)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), "null") {
		t.Fatalf("JSON must never contain null: %s", rawJSON)
	}
	var m map[string]any
	_ = json.Unmarshal(rawJSON, &m)
	if len(m) != 14 {
		t.Fatalf("expected exact 14 JSON fields, got %d: %s", len(m), rawJSON)
	}
}

func TestLoadServersDirAndEligibility(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "000.ini"), []byte("crid=60c0ffeec0ffeec0ffeec0ffeec0ffee\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "001.ini"), []byte("uuid=019e9a00-1000-7000-8000-000000000001\ncrid=60c0ffeec0ffeec0ffeec0ffeec0ffee\nid=99\nlo4=1.2.3.4\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "002.ini"), []byte("uuid=019e9a05-2000-7111-8222-000000000002\ncrid=60c0ffeec0ffeec0ffeec0ffeec0ffee\n"), 0o644) // colisão de crid com 001

	inv, err := LoadServersDir(dir, nil)
	if err != nil {
		t.Fatalf("LoadServersDir: %v", err)
	}
	if len(inv) != 2 {
		t.Fatalf("expected 2 valid files (001, 002), got %d", len(inv))
	}
	s1 := inv["001"]
	if s1.ID != 1 || s1.Role != "core" || s1.Name != "srv-001" || s1.Lo4 != "169.254.252.1" {
		t.Fatalf("unexpected s1: %+v", s1)
	}
	if !IsEligible(s1, inv) {
		t.Fatalf("expected s1 eligible")
	}
	if IsEligible(inv["002"], inv) {
		t.Fatalf("expected s2 ineligible due to duplicate crid with lower id 001")
	}
}
