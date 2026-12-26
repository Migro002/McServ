package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBedrockLog(t *testing.T) {
	for _, s := range []struct {
		line string
		want ev
	}{
		{"[2026-12-26 05:56:14:403 INFO] Player connected: Pepe Luis, xuid: 2535412345678901", ev{"join", "Pepe Luis", "2535412345678901"}},
		{"[2026-12-26 05:56:14:403 INFO] Player connected: Ana, xuid: ", ev{"join", "Ana", ""}},
		{"NO LOG FILE! - [2026-12-26 05:56:20:214 INFO] Player disconnected: Pepe, xuid: , pfid: ", ev{"leave", "Pepe", ""}},
		{"[2026-12-26 05:56:20:214 INFO] Player Spawned: Pepe xuid: , pfid: ", ev{}},
		{"[2026-12-26 05:56:20:214 WARN] Player connected: Pepe, xuid: 1", ev{}},
	} {
		if got := parseEvent(s.line, func(string) bool { return false }); got != s.want {
			t.Errorf("%s: %+v", s.line, got)
		}
	}
}

func TestBedrockSettings(t *testing.T) {
	d := t.TempDir()
	c := Config{RAM: "2G", Port: 19132, Kind: bedrock, Offline: true}
	p := filepath.Join(d, "server.properties")
	os.WriteFile(p, []byte("server-name=Dedicated Server\r\nallow-list=true\r\nlevel-name=mundo\r\n"), 0o644)
	if err := applySettings(d, c, map[string]string{"server-name": `Casa de Íñigo \o/`, "tick-distance": "6"}); err != nil {
		t.Fatal(err)
	}
	b, ps := readProps(d, c)
	if !strings.Contains(string(b), `server-name=Casa de Íñigo \o/`) || propValue(ps, "server-name", "") != `Casa de Íñigo \o/` || propValue(ps, "tick-distance", "") != "6" {
		t.Fatalf("Bedrock no usa los escapes de Java: %s", b)
	}
	if err := applySettings(d, c, map[string]string{"server-name": "a;b"}); err == nil {
		t.Error("aceptó un nombre con punto y coma")
	}
	if err := trySaveCfg(d, c); err != nil {
		t.Fatal(err)
	}
	if _, ps = readProps(d, c); propValue(ps, "allow-list", "") != "false" || propValue(ps, "server-port", "") != "19132" {
		t.Error("no premium con lista de permitidos no arranca")
	}
	if setWhitelist(d, c, true) == nil {
		t.Error("activó la lista de permitidos en no premium")
	}
}

func TestBedrockPeople(t *testing.T) {
	d := t.TempDir()
	c := Config{RAM: "2G", Port: 19132, Kind: bedrock}
	if err := writeCfg(d, c); err != nil {
		t.Fatal(err)
	}
	if err := setPerson(d, c, "whitelist", "Pepe Luis", true); err != nil {
		t.Fatal(err)
	}
	if setPerson(d, c, "ops", "Pepe Luis", true) == nil {
		t.Error("hizo operador a quien no ha entrado")
	}
	ps := map[string]Player{}
	apply(d, ps, "[2026-12-26 05:56:14:403 INFO] Player connected: Pepe Luis, xuid: 2535412345678901")
	savePlayers(d, ps)
	if bedrockOnline(d) != 1 {
		t.Error("no contó al jugador conectado")
	}
	if err := setPerson(d, c, "ops", "pepe luis", true); err != nil {
		t.Fatal(err)
	}
	m := peopleOf(d, c)
	if a, o := m["whitelist"].([]string), m["ops"].([]string); len(a) != 1 || a[0] != "Pepe Luis" || len(o) != 1 || o[0] != "Pepe Luis" {
		t.Errorf("%v", m)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "permissions.json")); !strings.Contains(string(b), `"xuid": "2535412345678901"`) {
		t.Errorf("%s", b)
	}
	if err := setPerson(d, c, "ops", "Pepe Luis", false); err != nil || len(peopleOf(d, c)["ops"].([]string)) != 0 {
		t.Error("no quitó al operador")
	}
}

func TestBedrockUpdateKeepsData(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("Bedrock solo existe para amd64")
	}
	var z bytes.Buffer
	w := zip.NewWriter(&z)
	for _, n := range []string{bedrockExe(), "server.properties", "allowlist.json", "behavior_packs/vanilla/a.json"} {
		f, _ := w.Create(n)
		f.Write([]byte("nuevo"))
	}
	w.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".zip") {
			w.Write(z.Bytes())
			return
		}
		w.Write([]byte(`{"result":{"links":[{"downloadType":"serverBedrockLinux","downloadUrl":"https://www.minecraft.net/bin-linux/bedrock-server-1.26.71.1.zip"},{"downloadType":"serverBedrockWindows","downloadUrl":"https://www.minecraft.net/bin-win/bedrock-server-1.26.71.1.zip"}]}}`))
	}))
	defer s.Close()
	old := http.DefaultTransport
	http.DefaultTransport = toServer{s}
	defer func() { http.DefaultTransport = old }()

	d := t.TempDir()
	c := Config{RAM: "2G", Port: 19132, Kind: bedrock, Version: "1.26.0.2"}
	if err := writeCfg(d, c); err != nil {
		t.Fatal(err)
	}
	for n, v := range map[string]string{bedrockExe(): "viejo", "server.properties": "level-name=world\n", "allowlist.json": "[]", "behavior_packs/mio/a.json": "mio", "worlds/world/level.dat": "mundo"} {
		os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		os.WriteFile(filepath.Join(d, n), []byte(v), 0o644)
	}
	if msg, err := updateBedrock(d); err != nil || !strings.Contains(msg, "1.26.71.1") {
		t.Fatal(msg, err)
	}
	for n, v := range map[string]string{bedrockExe(): "nuevo", "server.properties": "level-name=world", "allowlist.json": "[]", "behavior_packs/mio/a.json": "mio", "behavior_packs/vanilla/a.json": "nuevo", "worlds/world/level.dat": "mundo"} {
		if b, _ := os.ReadFile(filepath.Join(d, n)); !strings.HasPrefix(string(b), v) {
			t.Errorf("%s = %q", n, b)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(d, "worlds", "world.bak-*", "level.dat")); len(m) != 1 {
		t.Error("sin copia del mundo")
	}
	if msg, err := updateBedrock(d); err != nil || !strings.Contains(msg, "ya tienes") {
		t.Error(msg, err)
	}
}

// toServer manda cualquier petición al servidor de prueba.
type toServer struct{ s *httptest.Server }

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Host = strings.TrimPrefix(t.s.URL, "https://")
	return t.s.Client().Transport.RoundTrip(r)
}

func TestImportWorldOtherEdition(t *testing.T) {
	d, w := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(w, "level.dat"), nil, 0o644)
	c := Config{RAM: "2G", Port: 19132, Kind: bedrock}
	if err := writeCfg(d, c); err != nil {
		t.Fatal(err)
	}
	if err := tryImportWorld(d, w); err == nil || !strings.Contains(err.Error(), "edición") {
		t.Errorf("mundo de Java en Bedrock: %v", err)
	}
	os.MkdirAll(filepath.Join(w, "db"), 0o755)
	if err := tryImportWorld(d, w); err != nil {
		t.Fatal(err)
	}
	if !worldExists(d, c) {
		t.Error("no importó el mundo de Bedrock")
	}
}
