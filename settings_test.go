package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func has(known []setting, key string) bool {
	return slices.ContainsFunc(known, func(s setting) bool { return s.Key == key })
}

func TestBefore(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.8.9", "1.14", true}, {"1.21", "1.21.2", true}, {"1.21.9", "1.21.9", false}, {"1.21.11", "1.21.9", false}, {"26.1", "1.21.9", false}, {"", "1.8", false}, {"26w01a", "1.8", false}} {
		if before(c.a, c.b) != c.want {
			t.Errorf("before(%q, %q) != %v", c.a, c.b, c.want)
		}
	}
}

func TestPropEscape(t *testing.T) {
	for _, s := range []string{"", "§aÑandú 🎮", " espacio", `C:\a`, "uno\ndos", "a=b:c #d", `\u00e9`} {
		e := propEscape(s)
		if got := parseProps([]byte("motd=" + e + "\n")); len(got) != 1 || got[0].Value != s {
			t.Errorf("%q -> %q -> %+v", s, e, got)
		}
		for _, r := range e {
			if r > 0x7e {
				t.Errorf("%q no es ASCII", e)
			}
		}
	}
	// como lo escriben Java, un editor de Windows y uno en Latin-1
	got := parseProps([]byte("#c\r\nresource-pack=https\\://x/a.zip\r\n pvp : false\r\npvp=true\r\nvacia=\r\nmotd=\xf1\r\n"))
	want := []prop{{"resource-pack", "https://x/a.zip"}, {"pvp", "true"}, {"vacia", ""}, {"motd", "ñ"}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestSettingsByVersion(t *testing.T) {
	d := t.TempDir()
	put(t, d, "server.properties", "# mío\nserver-port=1\nmi-plugin=hola\ndifficulty=1")
	old, rest := settingsOf(d, Config{Version: "1.8.9"})
	if !has(old, "pvp") || !has(old, "level-seed") || has(old, "simulation-distance") || has(old, "pause-when-empty-seconds") {
		t.Errorf("1.8.9: %+v", old)
	}
	if len(rest) != 1 || rest[0].Key != "mi-plugin" {
		t.Errorf("resto: %+v", rest)
	}
	if err := applySettings(d, Config{Version: "1.8.9"}, map[string]string{"difficulty": "hard", "mi-plugin": "adiós"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "server.properties")); string(b) != "# mío\nserver-port=1\nmi-plugin=adi\\u00F3s\ndifficulty=3" {
		t.Errorf("%q", b)
	}
	if k, _ := settingsOf(d, Config{Version: "1.8.9"}); k[0].Value != "hard" {
		t.Errorf("dificultad: %+v", k[0])
	}
	put(t, d, "world/level.dat", "x")
	now, _ := settingsOf(d, Config{Version: "26.1"})
	if has(now, "pvp") || has(now, "level-seed") || has(now, "hardcore") || !has(now, "pause-when-empty-seconds") {
		t.Errorf("26.1: %+v", now)
	}
	for k, v := range map[string]string{"server-port": "1", "level-name": "../x", "inventada": "1", "max-players": "0", "gamemode": "x", "allow-flight": "si", "resource-pack": "file:///etc/passwd", "resource-pack-sha1": "zz", "level-seed": "1"} {
		if applySettings(d, Config{Version: "26.1"}, map[string]string{k: v}) == nil {
			t.Errorf("aceptó %s=%s", k, v)
		}
	}
}

// Sin salto de línea final, la clave nueva no debe pegarse a la última.
func TestSetPropNoNewline(t *testing.T) {
	if got := setProp("a=1", "b", "2"); got != "a=1\nb=2\n" {
		t.Errorf("%q", got)
	}
}

func TestPeopleOffline(t *testing.T) {
	d, c := t.TempDir(), Config{Version: "26.1", Offline: true}
	if u := offlineUUID("Notch"); u != "b50ad385-829d-3141-a216-7e7d7539ba7f" {
		t.Errorf("uuid: %s", u)
	}
	put(t, d, "ops.json", `[{"uuid":"viejo","name":"Ana","level":2},{"uuid":"x","name":"Luis","level":1,"extra":true}]`)
	for _, l := range []string{"whitelist", "ops", "banned"} {
		if err := setPerson(d, c, l, "Ana", true); err != nil {
			t.Fatal(l, err)
		}
	}
	if err := setPerson(d, c, "ips", "10.0.0.7", true); err != nil {
		t.Fatal(err)
	}
	p := peopleOf(d, c)
	for l, want := range map[string]string{"whitelist": "Ana", "ops": "Ana,Luis", "banned": "Ana", "ips": "10.0.0.7"} {
		if got := strings.Join(p[l].([]string), ","); got != want {
			t.Errorf("%s: %s", l, got)
		}
	}
	b, _ := os.ReadFile(filepath.Join(d, "ops.json"))
	if s := string(b); !strings.Contains(s, `"extra": true`) || strings.Contains(s, "viejo") || !strings.Contains(s, offlineUUID("Ana")) {
		t.Errorf("ops: %s", s)
	}
	if err := setPerson(d, c, "ops", "ana", false); err != nil || len(peopleOf(d, c)["ops"].([]string)) != 1 {
		t.Errorf("quitar: %v", err)
	}
	for _, bad := range [][2]string{{"ops", "a\nstop"}, {"ops", "dos nombres"}, {"ips", "Ana"}, {"otra", "Ana"}} {
		if setPerson(d, c, bad[0], bad[1], true) == nil {
			t.Errorf("aceptó %v", bad)
		}
	}
	if peopleOf(t.TempDir(), c)["on"] != false || peopleOf(t.TempDir(), Config{Version: "26.3"})["on"] != true {
		t.Error("whitelist por defecto: desactivada hasta 26.2, activada desde 26.3")
	}
	put(t, d, "whitelist.json", "{roto")
	if setPerson(d, c, "whitelist", "Eva", true) == nil {
		t.Error("no debe pisar un archivo que no entiende")
	}
	if setPerson(d, Config{Version: "1.7.2", Offline: true}, "ops", "Eva", true) == nil {
		t.Error("1.7.2 usa otros archivos")
	}
}

func TestProfile(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/steve" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"id":"`+strings.ReplaceAll(steveUUID, "-", "")+`","name":"Steve"}`)
	}))
	defer ts.Close()
	defer func(s string) { mojangAPI = s }(mojangAPI)
	mojangAPI = ts.URL + "/"
	if u, n, err := profile("steve"); err != nil || u != steveUUID || n != "Steve" {
		t.Errorf("%s %s %v", u, n, err)
	}
	if _, _, err := profile("nadie"); err == nil {
		t.Error("cuenta inexistente aceptada")
	}
}

func TestGaming(t *testing.T) {
	d, c := t.TempDir(), Config{Version: "26.1", RAM: "2G"}
	put(t, d, "server.properties", "view-distance=12\nsimulation-distance=4\npause-when-empty-seconds=-1\n")
	val := func(k string) string { _, ps := readProps(d, Config{}); return propValue(ps, k, "") }
	if err := setGaming(d, &c, true); err != nil || !c.Gaming {
		t.Fatal(err)
	}
	if val("view-distance") != "6" || val("simulation-distance") != "4" || val("pause-when-empty-seconds") != "60" {
		t.Errorf("activado: %+v", c.Before)
	}
	if a := strings.Join(memArgs(c), " "); strings.Contains(a, "-Xms") || !strings.Contains(a, "-Xmx2G") {
		t.Error(a)
	}
	b, _ := json.Marshal(c) // entre activar y quitar pasa por mcserv.json
	c = Config{}
	json.Unmarshal(b, &c)
	applySettings(d, c, map[string]string{"pause-when-empty-seconds": "30"}) // cambio posterior del usuario
	if err := setGaming(d, &c, false); err != nil || c.Gaming || len(c.Before) != 0 {
		t.Fatal(err)
	}
	if val("view-distance") != "12" || val("simulation-distance") != "4" || val("pause-when-empty-seconds") != "30" {
		t.Error("no volvieron los valores anteriores")
	}
}

func TestOnlineCount(t *testing.T) {
	reply := ""
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			io.ReadFull(c, make([]byte, 18))
			n := byte(len(reply))
			c.Write(append([]byte{n + 2, 0, n}, reply...))
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	for r, want := range map[string]int{`{"players":{"max":20,"online":3}}`: 3, `{"players":{"online":0}}`: 0, `{}`: -1, `basura`: -1} {
		reply = r
		if n, ok := onlineCount(port); ok != (want >= 0) || ok && n != want {
			t.Errorf("%s: %d %v", r, n, ok)
		}
	}
}

func TestIdleFor(t *testing.T) {
	m, t0 := map[string]time.Time{}, time.Now()
	at := func(ok bool, min int) bool {
		return idleFor(m, "a", ok, 5*time.Minute, t0.Add(time.Duration(min)*time.Minute))
	}
	if at(true, 0) || at(true, 4) || at(false, 5) || at(true, 6) || at(true, 10) || !at(true, 11) {
		t.Error("solo debe apagarse tras 5 minutos seguidos confirmados")
	}
}

// El chat no puede hacerse pasar por avisos del servidor: bloqueaba «Detener».
func TestChatCannotFakeState(t *testing.T) {
	log := filepath.Join(t.TempDir(), "latest.out")
	done := "[12:00:00] [Server thread/INFO]: Done (1.2s)! For help\n"
	chat := "[12:00:01] [Server thread/INFO]: <Steve> [12:00:01] [x/INFO]: Stopping server INFO]: Stopping server\n" +
		"[12:00:02 INFO]: [Not Secure] <Steve> Starting minecraft server version 1\n"
	os.WriteFile(log, []byte(done+chat), 0o644)
	p := &probe{}
	if p.scan(log); !p.ready || p.stopping {
		t.Errorf("%+v", p)
	}
	os.WriteFile(log, []byte(done+chat+"[12:00:03 INFO]: Stopping server\n"), 0o644)
	if p.scan(log); !p.stopping {
		t.Error("no vio el apagado real")
	}
}

func TestCatchUp(t *testing.T) {
	d := t.TempDir()
	savePlayers(d, map[string]Player{"Luis": {Online: true, Last: time.Now().Add(-time.Hour)}})
	put(t, d, "latest.out", "[12:00:01] [a/INFO]: UUID of player Ana is "+steveUUID+"\n[12:00:01] [a/INFO]: Ana joined the game\n"+
		"[12:00:02] [a/INFO]: Eva joined the game\n[12:00:03] [a/INFO]: Eva left the game\n[12:00:04] [a/INFO]: medi")
	catchUp(d, "x")
	ps := loadPlayers(d)
	if !ps["Ana"].Online || ps["Ana"].UUID != steveUUID || ps["Eva"].Online || ps["Eva"].Last.IsZero() || ps["Luis"].Online {
		t.Errorf("%+v", ps)
	}
	if err := restore(d, "Ana", "20250101-000000-join.dat"); err == nil || !strings.Contains(err.Error(), "conectado") {
		t.Errorf("restaurar con Ana dentro: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(d, "latest.out"))
	if want := int64(len(b) - len("[12:00:04] [a/INFO]: medi")); offs["x"] != want {
		t.Errorf("posición %d, quería %d", offs["x"], want)
	}
}

func TestHandEditedProps(t *testing.T) {
	d := t.TempDir()
	put(t, d, "mcserv.json", `{"ram":"2G","port":25565}`)
	put(t, d, "server.properties", "server-port=25999\nonline-mode=false\n")
	if c, err := tryCfg(d); err != nil || c.Port != 25999 || !c.Offline {
		t.Errorf("%+v %v", c, err)
	}
	put(t, d, "server.properties", "server-port=hola\n")
	if c, _ := tryCfg(d); c.Port != 25565 || c.Offline {
		t.Errorf("%+v", c)
	}
}
