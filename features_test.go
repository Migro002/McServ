package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseEvent(t *testing.T) {
	on := func(n string) bool { return n == "Steve" }
	for line, want := range map[string]ev{
		"[12:00:01] [User Authenticator #1/INFO]: UUID of player Steve is 069a79f4-44e9-4726-a5be-fca90e38aaf5": {"uuid", "Steve", "069a79f4-44e9-4726-a5be-fca90e38aaf5"},
		"[12:00:02] [Server thread/INFO]: Steve joined the game":                                                {"join", "Steve", ""},
		"[12:00:03 INFO]: Steve left the game":                                                                  {"leave", "Steve", ""}, // formato de Paper
		"\x1b[33m[12:00:04 INFO]: Steve fell from a high place\x1b[0m":                                          {"death", "Steve", ""},
		"[12:00:05] [Server thread/INFO]: Steve was slain by Zombie":                                            {"death", "Steve", ""},
		"[12:00:06] [Server thread/INFO]: Alex was slain by Zombie":                                             {}, // Alex no está conectado
		"[12:00:07] [Server thread/INFO]: <Steve> hola":                                                         {},
		"[12:00:08] [Server thread/INFO]: Steve has made the advancement [Stone Age]":                           {},
		"[12:00:09] [Server thread/INFO]: Steve lost connection: Disconnected":                                  {},
		"[12:00:10] [Server thread/WARN]: Steve fell from a high place":                                         {},
		"basura": {},
	} {
		if got := parseEvent(line, on); got != want {
			t.Errorf("%q: %v, quería %v", line, got, want)
		}
	}
}

// mundo con datos de Steve en la carpeta que pida el test (players/data o playerdata)
func fakeWorld(t *testing.T, rel, uuid, content string) string {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "world", rel), 0o755)
	os.WriteFile(filepath.Join(d, "world", rel, uuid+".dat"), []byte(content), 0o644)
	return d
}

const steveUUID = "069a79f4-44e9-4726-a5be-fca90e38aaf5"

func TestBackupsAndRestore(t *testing.T) {
	for _, rel := range []string{"players/data", "playerdata"} { // 26.1+ y versiones anteriores
		d := fakeWorld(t, rel, steveUUID, "inventario-1")
		ps := map[string]Player{}
		for _, l := range []string{
			"[12:00:01] [User Authenticator #1/INFO]: UUID of player Steve is " + steveUUID,
			"[12:00:02] [Server thread/INFO]: Steve joined the game",
			"", // pausa: las copias se ordenan por segundo
			"[12:00:05] [Server thread/INFO]: Steve was slain by Zombie",
		} {
			if l == "" {
				time.Sleep(1100 * time.Millisecond)
				continue
			}
			apply(d, ps, l)
		}
		if !ps["Steve"].Online {
			t.Fatalf("%s: debería estar conectado", rel)
		}
		got := backups(d, "Steve")
		if len(got) != 2 || got[0].Why != "death" || got[1].Why != "join" {
			t.Fatalf("%s: copias %+v", rel, got)
		}
		if err := restore(d, "Steve", got[0].File); err == nil { // savePlayers no se llamó: fingimos que guardó
			t.Errorf("restaurar con el jugador conectado debía fallar")
		}
		savePlayers(d, ps)
		ps["Steve"] = Player{UUID: steveUUID, Last: time.Now()} // salió
		savePlayers(d, ps)
		os.WriteFile(filepath.Join(d, "world", rel, steveUUID+".dat"), []byte("inventario-vacio"), 0o644)
		if err := restore(d, "Steve", got[1].File); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(d, "world", rel, steveUUID+".dat")); string(b) != "inventario-1" {
			t.Errorf("%s: no se restauró: %q", rel, b)
		}
		if restore(d, "Steve", "../../etc/passwd") == nil || restore(d, "../x", got[0].File) == nil {
			t.Errorf("restore debe rechazar rutas raras")
		}
	}
}

func TestSweepKeepsPreviousFiveMinutes(t *testing.T) {
	d := t.TempDir()
	now := time.Now()
	dir := filepath.Join(d, "respaldos", "Steve")
	var names []string
	for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute, 2 * time.Minute} {
		n := now.Add(-ago).Format(stampFmt) + "-leave.dat"
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
		names = append(names, n)
	}
	exists := func(n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }
	sweep(d, now)
	if exists(names[0]) || !exists(names[1]) || !exists(names[2]) { // la más nueva tiene 2 min: la anterior aún se conserva
		t.Errorf("sweep ahora: %v %v %v", exists(names[0]), exists(names[1]), exists(names[2]))
	}
	sweep(d, now.Add(4*time.Minute)) // la más nueva ya cumple 6 min
	if exists(names[1]) || !exists(names[2]) {
		t.Errorf("sweep +4min: %v %v", exists(names[1]), exists(names[2]))
	}
}

func TestInvites(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	d := filepath.Join(root(), "mundo")
	os.MkdirAll(d, 0o755)
	os.WriteFile(filepath.Join(d, "mcserv.json"), []byte(`{"ram":"2G","port":25565}`), 0o644)

	if c := newCode(); len(c) != 9 || c[4] != '-' || strings.ContainsAny(c, "01OI") {
		t.Errorf("código raro: %q", c)
	}
	inv, err := createInvite("mundo", "  Pedro\n")
	if err != nil || inv.Label != "Pedro" {
		t.Fatalf("createInvite: %v %+v", err, inv)
	}
	if _, err := createInvite("no-existe", ""); err == nil {
		t.Errorf("debe rechazar servidores inexistentes")
	}
	if _, err := createInvite("../x", ""); err == nil {
		t.Errorf("debe rechazar nombres inválidos")
	}
	for _, c := range []string{inv.Code, strings.ToLower(inv.Code), strings.ReplaceAll(inv.Code, "-", " ")} {
		if _, ok := findInvite(c); !ok {
			t.Errorf("no encontró %q", c)
		}
	}
	if _, ok := findInvite("AAAA-AAAA"); ok {
		t.Errorf("código falso aceptado")
	}

	// lo que ven los amigos: código malo = 403, bueno = estado; 10 fallos bloquean a esa IP
	srv := httptest.NewServer(guestMux())
	defer srv.Close()
	get := func(code string) int {
		req, _ := http.NewRequest("GET", srv.URL+"/g/status", nil)
		req.Header.Set("X-Code", code)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if r.StatusCode == 200 {
			var s struct{ Server, State string }
			json.NewDecoder(r.Body).Decode(&s)
			if s.Server != "mundo" || s.State != "detenido" {
				t.Errorf("status: %+v", s)
			}
		}
		return r.StatusCode
	}
	if get(inv.Code) != 200 {
		t.Fatal("código bueno rechazado")
	}
	for i := 0; i < maxFails; i++ {
		if get("ZZZZ-ZZZZ") != 403 {
			t.Fatal("código malo debía dar 403")
		}
	}
	if get(inv.Code) != 429 {
		t.Errorf("tras %d fallos la IP debía quedar bloqueada", maxFails)
	}
	if err := deleteInvite(inv.Code); err != nil {
		t.Fatal(err)
	}
	if _, ok := findInvite(inv.Code); ok {
		t.Errorf("el código borrado sigue valiendo")
	}
}

func TestTooManyExpires(t *testing.T) {
	now := time.Now()
	for i := 0; i < maxFails; i++ {
		addFail("9.9.9.9", now)
	}
	if !tooMany("9.9.9.9", now) || tooMany("9.9.9.9", now.Add(failWindow+time.Second)) {
		t.Errorf("el bloqueo debe valer 5 min")
	}
}

func TestPaperAndFabricURL(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/paper/26.1/builds":
			w.Write([]byte(`[{"channel":"ALPHA","downloads":{"server:default":{"url":"http://x/alpha.jar"}}},{"channel":"STABLE","downloads":{"server:default":{"url":"http://x/stable.jar"}}}]`))
		case "/paper/27.0/builds":
			w.Write([]byte(`[{"channel":"ALPHA","downloads":{"server:default":{"url":"http://x/alpha.jar"}}}]`))
		case "/fabric/versions/loader/26.1":
			w.Write([]byte(`[{"loader":{"version":"0.20.0-beta","stable":false}},{"loader":{"version":"0.19.2","stable":true}}]`))
		case "/fabric/versions/installer":
			w.Write([]byte(`[{"version":"1.1.0","stable":true}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	paperAPI, fabricMeta = ts.URL+"/paper/", ts.URL+"/fabric"
	if u, err := paperURL("26.1"); err != nil || u != "http://x/stable.jar" {
		t.Errorf("paper estable: %q %v", u, err)
	}
	if _, err := paperURL("27.0"); err == nil {
		t.Errorf("sin build estable debía fallar")
	}
	if _, err := paperURL("1.0"); err == nil {
		t.Errorf("versión inexistente debía fallar")
	}
	if u, err := fabricURL("26.1"); err != nil || u != ts.URL+"/fabric/versions/loader/26.1/0.19.2/1.1.0/server/jar" {
		t.Errorf("fabric: %q %v", u, err)
	}
	if _, err := fabricURL("1.0"); err == nil {
		t.Errorf("fabric sin esa versión debía fallar")
	}
}

func TestModsOnlyJars(t *testing.T) {
	for n, want := range map[string]bool{"fabric-api-0.100.0+1.21.jar": true, "Plugin (1).jar": true, "a.JAR": false, "../x.jar": false, ".oculto.jar": false, "x.zip": false, "a/b.jar": false} {
		if validJar(n) != want {
			t.Errorf("validJar(%q) != %v", n, want)
		}
	}
	d := t.TempDir()
	if err := addMod(d, Config{}, "a.jar", strings.NewReader("x")); err == nil {
		t.Errorf("vanilla no admite mods")
	}
	c := Config{Kind: "fabric"}
	if err := addMod(d, c, "m.jar", strings.NewReader("jar")); err != nil {
		t.Fatal(err)
	}
	if f := listMods(d, c); len(f) != 1 || f[0].Name != "m.jar" || f[0].Size != 3 {
		t.Errorf("listMods: %+v", f)
	}
	if err := addMod(d, c, "../../evil.jar", strings.NewReader("x")); err == nil {
		t.Errorf("ruta fuera de mods/ aceptada")
	}
}

// Consola de verdad: un "java" falso que responde a lo que le llega por stdin.
func TestConsole(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "java"), []byte("#!/bin/sh\necho listo\nwhile read l; do echo \"recibido:$l\"; done\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	d := t.TempDir()
	if err := sendCmd(d, "say hola"); err == nil {
		t.Errorf("con el servidor apagado debía fallar")
	}
	start(d, Config{RAM: "1G", Port: 25565})
	pid, up := pidOf(d)
	if !up {
		t.Fatal("no arrancó")
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	if err := sendCmd(d, "say hola\nstop"); err != nil { // un solo comando aunque traiga saltos de línea
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if b, _ := os.ReadFile(filepath.Join(d, "latest.out")); strings.Contains(string(b), "recibido:say hola stop") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	b, _ := os.ReadFile(filepath.Join(d, "latest.out"))
	t.Errorf("el comando no llegó al servidor; log: %q", b)
}

func TestInstallLauncher(t *testing.T) {
	data := t.TempDir()
	if err := installLauncher("/opt/mi carpeta/mcserv", data); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(data, "applications", "mcserv.desktop"))
	icon := filepath.Join(data, "icons", "hicolor", "scalable", "apps", "mcserv.svg")
	for _, want := range []string{`Exec="/opt/mi carpeta/mcserv" ui`, "Terminal=false", "Icon=" + icon} {
		if !strings.Contains(string(b), want) {
			t.Errorf("falta %q en:\n%s", want, b)
		}
	}
	if _, err := os.Stat(icon); err != nil {
		t.Errorf("falta el icono")
	}
}
