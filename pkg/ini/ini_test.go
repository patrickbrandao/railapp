package ini

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSectionlessAndEdgeCases(t *testing.T) {
	raw := "\uFEFF# Comentario inicial\r\n" +
		"; outro comentario\n" +
		"[section_invalida]\n" +
		"linha_sem_igual\n" +
		"BADKEY=123\n" +
		"psk = \"qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU=\" \r\n" +
		"dup=primeiro\n" +
		"dup='segundo#nao_comentario'\n" +
		"ctrl=abc\x07def\n"

	var warnings []string
	doc := Parse("test.ini", []byte(raw), func(file string, line int, key string, msg string) {
		warnings = append(warnings, msg)
	})

	psk, _, ok := doc.LastRaw("psk")
	if !ok || psk != "qxakHWyngxvIGXUe8Q+wY8BKYI8gO9dp74r6bVpPALU=" {
		t.Fatalf("unexpected psk: %q (ok=%v)", psk, ok)
	}
	dup, _, ok := doc.LastRaw("dup")
	if !ok || dup != "segundo#nao_comentario" {
		t.Fatalf("unexpected dup: %q", dup)
	}
	if _, _, ok := doc.LastRaw("ctrl"); ok {
		t.Fatalf("control character line must be rejected")
	}
	if len(warnings) != 5 {
		t.Fatalf("expected 5 warnings (section, missing '=', BADKEY, dup, ctrl), got %d: %v", len(warnings), warnings)
	}
}

func TestAtomicWriteUpsertAndMachineID(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "sample.ini")
	if err := WriteFileAtomic(p, 0o700, 0o600, []byte("# header\nstatus=on\n")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600, got %04o", st.Mode().Perm())
	}

	u := NewUUIDv7()
	if _, ok := ParseCanonicalUUIDv7(strings.ToUpper(u)); !ok {
		t.Fatalf("expected valid UUIDv7 for %s", u)
	}
	if _, ok := ParseCanonicalUUIDv7("550e8400-e29b-41d4-a716-446655440000"); ok {
		t.Fatalf("UUIDv4 must be rejected")
	}

	if err := UpsertKeyInFile(p, "uuid", u, 0o700, 0o600); err != nil {
		t.Fatalf("UpsertKeyInFile: %v", err)
	}
	doc, err := ParseFile(p, nil)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	gotU, _, _ := doc.LastRaw("uuid")
	if gotU != u {
		t.Fatalf("expected %s, got %s", u, gotU)
	}

	// Machine-ID validation
	midFile := filepath.Join(dir, "machine-id")
	_ = os.WriteFile(midFile, []byte("10c0ffeec0ffeec0ffeec0ffeec0ffee\n"), 0o644)
	crid, err := ReadStrictMachineID(midFile)
	if err != nil || crid != "10c0ffeec0ffeec0ffeec0ffeec0ffee" {
		t.Fatalf("ReadStrictMachineID failed: %q, %v", crid, err)
	}

	_ = os.WriteFile(midFile, []byte(strings.Repeat("0", 32)+"\n"), 0o644)
	if _, err := ReadStrictMachineID(midFile); err == nil {
		t.Fatalf("expected error on all-zero machine-id")
	}

	// GPS location validation
	gpsFile := filepath.Join(dir, "gps-location")
	if _, err := ReadStrictGPSLocation(gpsFile); err == nil {
		t.Fatalf("expected error on missing gps-location")
	}
	_ = os.WriteFile(gpsFile, []byte(" -23.550520 , -46.633308 \nignored\n"), 0o644)
	if g, err := ReadStrictGPSLocation(gpsFile); err != nil || g != "-23.550520,-46.633308" {
		t.Fatalf("ReadStrictGPSLocation failed: %q, %v", g, err)
	}
	for _, bad := range []string{"", "0,0", "0.0,-0.000", "91,10", "-90.1,10", "10,180.5", "10", "10,20,30", "+10,20", "10.,20", "1e1,20", "10N,20W", "10;20", "abc,def"} {
		if g, ok := NormalizeGPS(bad); ok {
			t.Fatalf("NormalizeGPS(%q) must be invalid, got %q", bad, g)
		}
	}
	for _, good := range []string{"-23.550520123456789,-46.633308123456789", "90,-180", "0,10", "45.5,0"} {
		if g, ok := NormalizeGPS(good); !ok || g != good {
			t.Fatalf("NormalizeGPS(%q) must be valid, got %q %v", good, g, ok)
		}
	}

	if c, ok := NormalizeCRIDINI("60c0ffee-c0ff-eec0-ffee-c0ffeec0ffee"); !ok || c != "60c0ffeec0ffeec0ffeec0ffeec0ffee" {
		t.Fatalf("NormalizeCRIDINI hyphenated failed: %q %v", c, ok)
	}
}
