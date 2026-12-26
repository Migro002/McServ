package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFloodgateLog(t *testing.T) {
	const id = "00000000-0000-0000-0009-01f2a3b4c5d6"
	for l, want := range map[string]ev{
		"[06:32:44 INFO]: [floodgate] Floodgate player logged in as .Ana joined (UUID: " + id + ")":      {"uuid", ".Ana", id},
		"[06:32:39] [pool-4-thread-1/INFO]: Floodgate player who is logged in as .Ana " + id + " joined": {"uuid", ".Ana", id},
		"[06:34:31] [Server thread/INFO]: System chat: Eva left the game":                                {"leave", "Eva", ""},
		"[06:32:44 INFO]: .Ana joined the game":                                                          {"join", ".Ana", ""},
		"[06:32:44 INFO]: <Eva> Floodgate player logged in as .Ana joined (UUID: " + id + ")":            {},
	} {
		if got := parseEvent(l, func(string) bool { return false }); got != want {
			t.Errorf("%s: %+v", l, got)
		}
	}
	for _, n := range []string{"..", ".", "../x", "..a", ".a/b"} {
		if playerRe.MatchString(n) || gamertagRe.MatchString(n) {
			t.Errorf("aceptó %q, que se usa como nombre de carpeta", n)
		}
	}
}

func TestGeyserPort(t *testing.T) {
	d := t.TempDir()
	c := Config{RAM: "2G", Port: 25565, Kind: "paper", Geyser: 19132}
	os.MkdirAll(filepath.Join(d, "plugins"), 0o755)
	if geyserPort(d, c) != 0 {
		t.Error("sin Geyser no hay puerto")
	}
	p := filepath.Join(d, "plugins", "Geyser-Spigot.jar")
	os.WriteFile(p, nil, 0o644)
	if geyserPort(d, c) != 19132 {
		t.Error("no reconoció Geyser")
	}
	os.Rename(p, p+modOff)
	if geyserPort(d, c) != 0 {
		t.Error("está desactivado")
	}
	c.Geyser = c.Port
	if checkCfg(c) == nil {
		t.Error("aceptó el mismo puerto para Java y Bedrock")
	}
}

func TestBedrockPersonOnJava(t *testing.T) {
	d := t.TempDir()
	c := Config{RAM: "2G", Port: 25565, Kind: "paper", Version: "1.21.11"}
	if err := writeCfg(d, c); err != nil {
		t.Fatal(err)
	}
	if setPerson(d, c, "whitelist", ".Ana", true) == nil {
		t.Error("añadió a alguien de Bedrock sin saber su identificador")
	}
	const id = "00000000-0000-0000-0009-01f2a3b4c5d6"
	savePlayers(d, map[string]Player{".Ana": {UUID: id}})
	if err := setPerson(d, c, "whitelist", ".Ana", true); err != nil {
		t.Fatal(err)
	}
	if es, _ := readPeople(d, "whitelist.json"); len(es) != 1 || es[0]["uuid"] != id {
		t.Errorf("%v", es)
	}
}
