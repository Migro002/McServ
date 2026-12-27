package main

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, d, rel, s string) {
	p := filepath.Join(d, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExportImportRoundTrip(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	d := filepath.Join(root(), "uno")
	put(t, d, "mcserv.json", `{"ram":"2G","port":25565,"kind":"paper","javaPath":"/home/fulano/java"}`)
	keep := map[string]string{
		"server.jar": "jar", "libraries/a/b.jar": "lib", "mimundo/level.dat": "w", "mimundo_nether/level.dat": "n",
		"plugins/x.jar": "p", "respaldos/Steve/a.dat": "r", "ops.json": "[]",
	}
	for k, v := range keep {
		put(t, d, k, v)
	}
	put(t, d, "server.properties", "server-port=25565\nlevel-name=mimundo\nrcon.password=hunter2\n")
	put(t, d, "plugins/bot/config.yml", "Token: \"abc\"\nuse-token: true\nname: hola\n")
	junk := []string{"copias/20260101-000000.zip", "mcserv.pid", "cache/big.jar", "mimundo/session.lock", "plugins/AuthMe/authme.db", "x.tmp", "latest.out", "key.pem"}
	for _, k := range junk {
		put(t, d, k, "")
	}

	out := filepath.Join(t.TempDir(), "uno.zip")
	all := exportOpts{Worlds: true, Config: true, Addons: true, Backups: true, Other: true, Server: true}
	if _, err := exportServer(context.Background(), d, out, all, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := exportServer(context.Background(), d, out, all, func(int64, int64) {}); err == nil {
		t.Error("no debe sobrescribir")
	}
	z, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open("mcserv.json")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(f); strings.Contains(string(b), "fulano") || !strings.Contains(string(b), "paper") {
		t.Errorf("mcserv.json exportado: %s", b)
	}
	z.Close()
	if _, err := importServer("dos", out, ""); err != nil {
		t.Fatal(err)
	}
	d2 := filepath.Join(root(), "dos")
	for k, v := range keep {
		if b, _ := os.ReadFile(filepath.Join(d2, k)); string(b) != v {
			t.Errorf("%s: %q", k, b)
		}
	}
	for _, k := range junk {
		if _, err := os.Stat(filepath.Join(d2, k)); err == nil {
			t.Errorf("no debía viajar: %s", k)
		}
	}
	props, _ := os.ReadFile(filepath.Join(d2, "server.properties"))
	cfg, _ := os.ReadFile(filepath.Join(d2, "plugins/bot/config.yml"))
	if strings.Contains(string(props), "hunter2") || !strings.Contains(string(props), "level-name=mimundo") ||
		!strings.Contains(string(props), "server-port=25566") {
		t.Errorf("properties: %q", props)
	}
	if string(cfg) != "Token: \"\"\nuse-token: true\nname: hola\n" {
		t.Errorf("redacción: %q", cfg)
	}
	if _, err := importServer("dos", out, ""); err == nil {
		t.Error("no debe pisar un servidor")
	}

	// cancelar no deja nada en el destino
	ctx, cancel := context.WithCancel(context.Background())
	dst := t.TempDir()
	_, err = exportServer(ctx, d, filepath.Join(dst, "c.zip"), all, func(int64, int64) { cancel() })
	if left, _ := os.ReadDir(dst); !errors.Is(err, context.Canceled) || len(left) != 0 {
		t.Errorf("cancelar: %v %v", err, left)
	}
	// con otra operación en curso no se exporta
	unlock, _ := lock(d)
	defer unlock()
	if _, err := exportServer(context.Background(), d, filepath.Join(dst, "l.zip"), all, func(int64, int64) {}); err == nil {
		t.Error("el bloqueo no funcionó")
	}
}

func TestStatusAndLogChunk(t *testing.T) {
	d := t.TempDir()
	if s, _, _ := status(d); s != stOff {
		t.Error(s)
	}
	put(t, d, "mcserv.pid", "999999999")
	put(t, d, "latest.out", "boom\n")
	if s, _, _ := status(d); s != stError {
		t.Error("caída:", s)
	}
	put(t, d, "latest.out", "boom\n[12:00:00 INFO]: Stopping server\n")
	if s, _, _ := status(d); s != stOff {
		t.Error("apagado desde consola:", s)
	}
	p := filepath.Join(d, "latest.out")
	put(t, d, "latest.out", "a\nb\nc")
	b, pos, id, reset := logChunk(p, -1, 0)
	if string(b) != "a\nb\n" || pos != 4 || !reset {
		t.Fatalf("%q %d %v", b, pos, reset)
	}
	put(t, d, "latest.out", "a\nb\nc\n")
	if b, _, _, reset = logChunk(p, pos, id); string(b) != "c\n" || reset {
		t.Fatalf("incremental: %q %v", b, reset)
	}
}
