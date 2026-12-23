package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestValidRAM(t *testing.T) {
	for s, want := range map[string]bool{"2G": true, "512M": true, "0G": false, "2": false, "2g": false, "-1G": false, "": false} {
		if validRAM(s) != want {
			t.Errorf("validRAM(%q) != %v", s, want)
		}
	}
}

func TestSetPort(t *testing.T) {
	if got := setPort("a=1\nserver-port=1\nb=2\n", 9); got != "a=1\nserver-port=9\nb=2\n" {
		t.Errorf("reemplazo: %q", got)
	}
	if got := setPort("", 9); got != "server-port=9\n" {
		t.Errorf("alta: %q", got)
	}
}

func TestValidName(t *testing.T) {
	for s, want := range map[string]bool{"survival": true, "mi-server_2": true, "": false, "..": false, "a/b": false, ".x": false} {
		if validName(s) != want {
			t.Errorf("validName(%q) != %v", s, want)
		}
	}
}

func TestImportWorld(t *testing.T) {
	d, src := t.TempDir(), t.TempDir()
	zp := filepath.Join(src, "w.zip")
	f, _ := os.Create(zp)
	z := zip.NewWriter(f)
	for _, n := range []string{"MiMundo/level.dat", "MiMundo/region/r.0.0.mca"} { // carpeta envolvente
		w, _ := z.Create(n)
		w.Write([]byte("x"))
	}
	z.Close()
	f.Close()

	importWorld(d, zp)
	for _, p := range []string{"world/level.dat", "world/region/r.0.0.mca"} {
		if _, err := os.Stat(filepath.Join(d, p)); err != nil {
			t.Fatalf("falta %s", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(d, "server.properties")); string(b) != "level-name=world\n" {
		t.Errorf("properties: %q", b)
	}

	// segunda importación desde carpeta: el mundo previo se respalda, no se pierde
	os.MkdirAll(filepath.Join(src, "otro"), 0o755)
	os.WriteFile(filepath.Join(src, "otro", "level.dat"), []byte("y"), 0o644)
	importWorld(d, filepath.Join(src, "otro"))
	if baks, _ := filepath.Glob(filepath.Join(d, "world.bak-*")); len(baks) != 1 {
		t.Errorf("respaldos: %v", baks)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "world", "level.dat")); string(b) != "y" {
		t.Errorf("no quedó el mundo nuevo")
	}
}

func TestReleaseIDs(t *testing.T) {
	var m manifest
	for _, v := range []struct{ id, typ string }{
		{"26w01a", "snapshot"}, {"1.21.4", "release"}, {"1.21.4-rc1", "snapshot"}, {"1.2.5", "release"}, {"1.2.4", "release"}, {"b1.7.3", "old_beta"},
	} {
		m.Versions = append(m.Versions, struct{ ID, Type, URL string }{v.id, v.typ, ""})
	}
	got := releaseIDs(m)
	if len(got) != 2 || got[0] != "1.21.4" || got[1] != "1.2.5" {
		t.Errorf("releaseIDs: %v", got)
	}
}

func TestSaveCfgOffline(t *testing.T) {
	d := t.TempDir()
	saveCfg(d, Config{RAM: "2G", Port: 25570, Offline: true})
	b, _ := os.ReadFile(filepath.Join(d, "server.properties"))
	if string(b) != "server-port=25570\nonline-mode=false\n" {
		t.Errorf("offline: %q", b)
	}
	saveCfg(d, Config{RAM: "2G", Port: 25570})
	b, _ = os.ReadFile(filepath.Join(d, "server.properties"))
	if string(b) != "server-port=25570\nonline-mode=true\n" {
		t.Errorf("online: %q", b)
	}
}
