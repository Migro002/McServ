package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func read(d, rel string) string {
	b, _ := os.ReadFile(filepath.Join(d, rel))
	return string(b)
}

func TestCopyAndRestoreWorld(t *testing.T) {
	for _, tc := range []struct{ kind, world string }{{"paper", "mi mundo"}, {bedrock, "worlds/mi mundo"}} {
		d := t.TempDir()
		put(t, d, "mcserv.json", `{"ram":"1G","port":25565,"kind":"`+tc.kind+`"}`)
		put(t, d, "server.properties", "level-name=mi mundo\n")
		if _, err := copyWorld(d); err == nil {
			t.Fatal("sin mundo debía fallar")
		}
		put(t, d, tc.world+"/level.dat", "bueno")
		put(t, d, tc.world+"/region/r.0.0.mca", "casa")
		put(t, d, tc.world+"/session.lock", "x")
		if tc.kind == bedrock {
			put(t, d, tc.world+"/db/CURRENT", "db")
		} else {
			put(t, d, tc.world+"_nether/DIM-1/r", "portal")
		}
		file, err := copyWorld(d)
		if err != nil {
			t.Fatal(err)
		}

		put(t, d, tc.world+"/level.dat", "roto")
		put(t, d, tc.world+"/region/r.9.9.mca", "posterior")
		if err := restoreWorld(d, file); err != nil {
			t.Fatal(err)
		}
		if read(d, tc.world+"/level.dat") != "bueno" || read(d, tc.world+"/region/r.0.0.mca") != "casa" {
			t.Errorf("%s: no volvió el mundo", tc.kind)
		}
		if tc.kind != bedrock && read(d, tc.world+"_nether/DIM-1/r") != "portal" {
			t.Error("no volvió el Nether")
		}
		for _, p := range []string{"/region/r.9.9.mca", "/session.lock"} {
			if _, err := os.Stat(filepath.Join(d, tc.world+p)); err == nil {
				t.Errorf("%s: sobra %s", tc.kind, p)
			}
		}
		if levelName(d) != "mi mundo" {
			t.Errorf("cambió el nombre del mundo: %q", levelName(d))
		}
		if baks, _ := filepath.Glob(filepath.Join(d, tc.world+".bak-*[0-9]", "level.dat")); len(baks) != 1 {
			t.Errorf("%s: el mundo reemplazado no se conservó: %v", tc.kind, baks)
		}
		if len(listCopies(d)) != 1 {
			t.Error("restaurar no debe gastar la copia")
		}

		// una copia dañada no toca el mundo
		b, _ := os.ReadFile(filepath.Join(d, copiesDir, file))
		put(t, d, copiesDir+"/20200101-000000.zip", string(b[:len(b)/2]))
		for _, f := range []string{"20200101-000000.zip", "20300101-000000.zip", "../mcserv.json", ""} {
			if restoreWorld(d, f) == nil || read(d, tc.world+"/level.dat") != "bueno" {
				t.Errorf("%s: restaurar %q debía fallar sin tocar nada", tc.kind, f)
			}
		}
	}
}

func TestCopyLimit(t *testing.T) {
	d := t.TempDir()
	put(t, d, "mcserv.json", `{"ram":"1G","port":25565,"copyKeep":2}`)
	put(t, d, "world/level.dat", "x")
	for _, f := range []string{"20200101-000000.zip", "20200102-000000.zip", "20200103-000000.zip", "la-mia.zip"} {
		put(t, d, copiesDir+"/"+f, "x")
	}
	file, err := copyWorld(d)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	ents, _ := os.ReadDir(filepath.Join(d, copiesDir))
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if want := []string{"20200103-000000.zip", file, "la-mia.zip"}; !reflect.DeepEqual(got, want) {
		t.Errorf("quedan %v, quería %v", got, want)
	}
}

func TestCopyDue(t *testing.T) {
	d, now := t.TempDir(), time.Now()
	c := Config{CopyEvery: 6}
	at := func(rel string, ago time.Duration) {
		put(t, d, rel, "x")
		if err := os.Chtimes(filepath.Join(d, rel), now, now.Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	if copyDue(d, c, now) {
		t.Error("todavía no hay mundo")
	}
	at("world/level.dat", time.Hour)
	if !copyDue(d, c, now) || copyDue(d, Config{}, now) {
		t.Error("la primera toca ya, salvo si están desactivadas")
	}
	at(copiesDir+"/20200101-000000.zip", 5*time.Hour)
	if copyDue(d, c, now) {
		t.Error("no han pasado 6 horas")
	}
	at(copiesDir+"/20200101-000000.zip", 7*time.Hour)
	if !copyDue(d, c, now) {
		t.Error("pasaron 7 horas y el mundo cambió")
	}
	at("world/level.dat", 8*time.Hour)
	if copyDue(d, c, now) {
		t.Error("el mundo no ha cambiado")
	}
}

func TestBedrockSaved(t *testing.T) {
	// línea real de Bedrock, con un mundo que lleva una coma
	got, err := bedrockSaved("a, b/db/CURRENT:16, a, b/db/000003.log:575, a, b/level.dat:3049", "a, b")
	if want := map[string]int64{"db/CURRENT": 16, "db/000003.log": 575, "level.dat": 3049}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
	for _, l := range []string{"", "world/../../x:1", "world/level.dat", "otro/level.dat:1", "world/level.dat:-1"} {
		if _, err := bedrockSaved(l, "world"); err == nil {
			t.Errorf("%q debía fallar", l)
		}
	}
}
