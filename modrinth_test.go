package main

import (
	"context"
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Modrinth de mentira: a (1 y 2) necesita b; c es incompatible con b; d necesita x, que no existe para esta versión.
func fakeModrinth(t *testing.T) {
	var ts *httptest.Server
	bad := map[string]bool{}
	ver := func(p, n, typ string, deps string) map[string]any {
		data := p + n
		sum := fmt.Sprintf("%x", sha512.Sum512([]byte(data)))
		if bad[p] {
			sum = strings.Repeat("0", 128)
		}
		var ds any
		json.Unmarshal([]byte("["+deps+"]"), &ds)
		return map[string]any{"id": data, "project_id": p, "version_number": n, "version_type": typ, "date_published": "2026-01-0" + n, "loaders": []string{"fabric"}, "game_versions": []string{"1.21.11"},
			"files": []any{map[string]any{"hashes": map[string]string{"sha512": sum}, "url": ts.URL + "/file/" + data, "filename": p + "-" + n + ".jar", "primary": true, "size": len(data)}}, "dependencies": ds}
	}
	need := func(p, kind string) string { return `{"project_id":"` + p + `","dependency_type":"` + kind + `"}` }
	bad["roto"] = true
	all := func() map[string][]map[string]any {
		return map[string][]map[string]any{
			"a": {ver("a", "3", "beta", ""), ver("a", "2", "release", need("b", "required")), ver("a", "1", "release", need("b", "required"))},
			"b": {ver("b", "1", "release", need("a", "required"))}, // dependencia circular
			"c": {ver("c", "1", "release", need("b", "incompatible"))},
			"d": {ver("d", "1", "release", need("x", "required"))}, "x": {}, "roto": {ver("roto", "1", "release", need("b", "required"))}}
	}
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var out any
		switch p := strings.Split(r.URL.Path, "/"); p[1] {
		case "file":
			w.Write([]byte(p[2]))
			return
		case "project":
			out = all()[p[2]]
		case "projects":
			out = []any{}
		case "version_files":
			var q struct{ Hashes []string }
			json.NewDecoder(r.Body).Decode(&q)
			m := map[string]any{}
			for _, h := range q.Hashes {
				for _, vs := range all() {
					for _, v := range vs {
						if v["files"].([]any)[0].(map[string]any)["hashes"].(map[string]string)["sha512"] == h {
							if m[h] = v; len(p) > 2 {
								m[h] = vs[0]
							}
						}
					}
				}
			}
			out = m
		}
		json.NewEncoder(w).Encode(out)
	}))
	oldAPI, oldLink := modrinthAPI, modLinkOK
	modrinthAPI, modLinkOK = ts.URL, func(*url.URL) bool { return true }
	t.Cleanup(func() { ts.Close(); modrinthAPI, modLinkOK = oldAPI, oldLink })
}

func TestModCenter(t *testing.T) {
	fakeModrinth(t)
	ctx, d, c := context.Background(), t.TempDir(), Config{Kind: "fabric", Version: "1.21.11"}
	nop := func(int64, int64) {}
	files := func() string {
		var n []string
		for _, f := range listMods(d, c) {
			n = append(n, f.Name)
		}
		return strings.Join(n, " ")
	}
	want := func(s string) {
		t.Helper()
		if files() != s {
			t.Fatalf("hay %q, quería %q", files(), s)
		}
	}
	put(t, d, "mods/a-1.jar", "a1") // puesto a mano: se reconoce por su huella
	put(t, d, "mods/propio.jar", "?")
	infos, _, err := checkMods(ctx, d, c)
	if err != nil || len(infos) != 2 || infos[0].Update != "2" || infos[1].Project != "" { // 2 y no 3: no pasa a beta
		t.Fatalf("%+v %v", infos, err)
	}
	if _, err := updateMods(ctx, d, c, []string{"a-1.jar"}, nop); err != nil {
		t.Fatal(err)
	}
	want("a-2.jar b-1.jar propio.jar") // y la dependencia que faltaba
	os.Remove(filepath.Join(d, "mods/b-1.jar"))
	for i := 0; i < 2; i++ { // la segunda vez no falta nada
		if _, err := installDeps(ctx, d, c, nop); err != nil {
			t.Fatal(err)
		}
		want("a-2.jar b-1.jar propio.jar")
	}
	for _, p := range []string{"a", "c", "d", "roto"} {
		if _, err := installMod(ctx, d, c, p, nop); err == nil {
			t.Errorf("%s tenía que fallar", p)
		}
		want("a-2.jar b-1.jar propio.jar")
	}
	if err := toggleMod(d, c, "a-2.jar"); err != nil {
		t.Fatal(err)
	}
	want("a-2.jar.disabled b-1.jar propio.jar")
	if err := removeMod(d, c, "propio.jar"); err != nil {
		t.Fatal(err)
	}
	h := modHistory(d)
	if len(h) != 4 || h[0].Why != "quitar propio.jar" || h[3].Count != 2 {
		t.Fatalf("%+v", h)
	}
	if err := restoreMods(d, c, h[3].ID); err != nil {
		t.Fatal(err)
	}
	want("a-1.jar propio.jar")
	if b, _ := os.ReadFile(filepath.Join(d, "mods/a-1.jar")); string(b) != "a1" {
		t.Errorf("contenido %q", b)
	}
	for _, id := range []string{"../world", ".tmp", "20200101-000000.000"} {
		if restoreMods(d, c, id) == nil {
			t.Errorf("restauró %q", id)
		}
	}
	want("a-1.jar propio.jar")
	for i := 0; i < keepSnaps+2; i++ {
		if _, err := snapMods(d, c, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if h = modHistory(d); len(h) > keepSnaps {
		t.Errorf("%d copias", len(h))
	}
	if err := restoreMods(d, c, h[len(h)-1].ID); err != nil { // la más vieja, que se jubila justo ahora
		t.Error(err)
	}
	want("a-1.jar propio.jar")
}

// Si falla al colocar el segundo archivo, vuelve lo que había.
func TestApplyModsRollback(t *testing.T) {
	fakeModrinth(t)
	d, c := t.TempDir(), Config{Kind: "fabric", Version: "1.21.11"}
	put(t, d, "mods/a-1.jar", "a1")
	put(t, d, "mods/b-1.jar", "otro archivo con ese nombre")
	if _, err := updateMods(context.Background(), d, c, []string{"a-1.jar"}, func(int64, int64) {}); err == nil {
		t.Fatal("tenía que fallar")
	}
	if b, _ := os.ReadFile(filepath.Join(d, "mods/a-1.jar")); string(b) != "a1" || len(listMods(d, c)) != 2 {
		t.Errorf("%q %+v", b, listMods(d, c))
	}
}
