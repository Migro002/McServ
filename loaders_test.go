package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestForgeVersions(t *testing.T) {
	for mc, want := range map[string]string{"1.21": "21.0.", "1.21.11": "21.11.", "1.20.4": "20.4.", "26.1": "26.1.0.", "26.1.2": "26.1.2."} {
		if got := neoPrefix(mc); got != want {
			t.Errorf("%s: %q", mc, got)
		}
	}
	for want, vs := range map[string][]string{
		"21.1.100":     {"21.1.9", "21.1.100", "21.1.20", "21.1.101-beta"},
		"21.2.10-beta": {"21.2.9-beta", "21.2.10-beta", "21.2.1-beta"},
		"":             nil,
	} {
		if got := newest(vs); got != want {
			t.Errorf("newest(%v) = %q", vs, got)
		}
	}
}

func TestRunArgs(t *testing.T) {
	d := t.TempDir()
	check := func(kind, want string) {
		t.Helper()
		got, err := runArgs(d, Config{Kind: kind})
		if want == "" && err == nil || want != "" && strings.Join(got, " ") != want {
			t.Errorf("%s: %q %v", kind, got, err)
		}
	}
	check("forge", "")
	put(t, d, "server.jar", "x")
	check("", "-jar server.jar")
	check("forge", "-jar server.jar") // hasta 1.16.5
	check("quilt", "")                // server.jar solo no basta: es el vanilla que carga Quilt
	put(t, d, quiltJar, "x")
	check("quilt", "-jar "+quiltJar)
	put(t, d, "libraries/net/minecraftforge/forge/1.20.1-47.4.0/unix_args.txt", "x")
	put(t, d, "libraries/net/minecraftforge/forge/1.20.1-47.4.0/win_args.txt", "x")
	got, err := runArgs(d, Config{Kind: "forge"})
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0], "@libraries/net/minecraftforge/forge/1.20.1-47.4.0/") {
		t.Errorf("%q %v", got, err)
	}
}

func TestForgeLog(t *testing.T) {
	for line, want := range map[string]string{
		`[05:06:04] [Server thread/INFO] [minecraft/DedicatedServer]: Done (3.8s)! For help`:                                  "Done (3.8s)! For help",
		`[26Dec2026 05:06:04.123] [Server thread/INFO] [net.minecraft.server.MinecraftServer/]: Ana joined the game`:          "Ana joined the game",
		`[26dic.2026 05:06:04.123] [Server thread/INFO] [net.minecraft.server.MinecraftServer/]: Ana joined the game`:         "Ana joined the game",
		`[05:06:04] [Server thread/INFO]: ?eAna?r?e joined the game?r`:                                                        "Ana joined the game",
		"[05:06:04] [Server thread/INFO]: §e§lAna\xa7r left the game":                                                         "Ana left the game",
		`[05:06:04] [Server thread/INFO]: <?rAna?r> ?rBob joined the game`:                                                    "<Ana> Bob joined the game",
		`[05:06:04] [Server thread/INFO]: [Rcon]: hola`:                                                                       "[Rcon]: hola",
		`[05:06:04] [Server thread/INFO] [minecraft/MinecraftServer]: <Ana> [05:06:04] [Server thread/INFO]: Stopping server`: "<Ana> [05:06:04] [Server thread/INFO]: Stopping server",
		`[05:06:04] [Server thread/WARN] [x/]: Done (`:                                                                        "",
	} {
		if got := infoMsg(line); got != want {
			t.Errorf("%s\n  %q", line, got)
		}
	}
}

func TestPurpur(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1.21.11" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"builds":{"latest":"2500"}}`)
	}))
	defer ts.Close()
	old := purpurAPI
	defer func() { purpurAPI = old }()
	purpurAPI = ts.URL + "/"
	if u, err := purpurURL("1.21.11"); err != nil || u != ts.URL+"/1.21.11/2500/download" {
		t.Error(u, err)
	}
	if _, err := purpurURL("1.0"); err == nil {
		t.Error("aceptó una versión que no existe")
	}
	if tg, err := targetOf(t.TempDir(), Config{Kind: "purpur", Version: "1.21.11"}); err != nil || !slices.Contains(tg.loaders, "paper") {
		t.Error(tg, err)
	}
}
