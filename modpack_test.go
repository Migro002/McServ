package main

import (
	"archive/zip"
	"bytes"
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

func mrpack(t *testing.T, index any, files map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "p.mrpack")
	if err := zipTo(p, func(z *zip.Writer) error {
		w, _ := z.Create(packIndex)
		json.NewEncoder(w).Encode(index)
		for n, s := range files {
			w, _ := z.Create(n)
			w.Write([]byte(s))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPack(t *testing.T) {
	fakeModrinth(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var jar bytes.Buffer // un lanzador de Fabric de mentira
	z := zip.NewWriter(&jar)
	w, _ := z.Create("install.properties")
	w.Write([]byte("fabric-loader-version=0.18.0\ngame-version=1.21.11\n"))
	z.Close()
	var asked []string
	ts := httptest.NewServer(nil)
	defer ts.Close()
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		switch {
		case r.URL.Path == "/manifest":
			fmt.Fprintf(w, `{"versions":[{"id":"1.21.11","type":"release","url":"%s/meta"}]}`, ts.URL)
		case r.URL.Path == "/meta":
			w.Write([]byte(`{"javaVersion":{"majorVersion":21}}`))
		case strings.HasSuffix(r.URL.Path, "/server/jar"):
			w.Write(jar.Bytes())
		case strings.HasPrefix(r.URL.Path, "/versions/loader/"):
			w.Write([]byte(`[{"loader":{"version":"0.20.0","stable":true}}]`))
		case r.URL.Path == "/versions/installer":
			w.Write([]byte(`[{"version":"1.1.0","stable":true}]`))
		case r.URL.Path == "/a1":
			w.Write([]byte("a1"))
		default:
			http.NotFound(w, r)
		}
	})
	oldMan, oldFab, oldLink := manifestURL, fabricMeta, packLinkOK
	defer func() { manifestURL, fabricMeta, packLinkOK = oldMan, oldFab, oldLink }()
	manifestURL, fabricMeta = ts.URL+"/manifest", ts.URL
	packLinkOK = func(u *url.URL) bool { return strings.HasPrefix(ts.URL, "http://"+u.Host) }

	file := func(path, server string, links ...string) map[string]any {
		return map[string]any{"path": path, "hashes": map[string]string{"sha512": fmt.Sprintf("%x", sha512.Sum512([]byte("a1")))},
			"env": map[string]string{"client": "required", "server": server}, "downloads": links, "fileSize": 2}
	}
	index := func(deps map[string]string, files ...any) map[string]any {
		return map[string]any{"formatVersion": 1, "game": "minecraft", "versionId": "1", "name": "Prueba", "files": files, "dependencies": deps}
	}
	fab := map[string]string{"minecraft": "1.21.11", "fabric-loader": "0.18.0"}
	nop := func(int64, int64) {}
	ctx, cfg := context.Background(), Config{RAM: "2G", Port: 25700, Offline: true}

	src := mrpack(t, index(fab, file("mods/a-1.jar", "required", "http://malo.example/x", ts.URL+"/404", ts.URL+"/a1"), file("mods/cliente.jar", "unsupported", ts.URL+"/404")),
		map[string]string{"overrides/config/x.json": "comun", "server-overrides/config/x.json": `{"token":"abc","n":1}`, "client-overrides/options.txt": "no",
			"overrides/mods/raro ñ.jar": "propio", "overrides/server.properties": "motd=hola\nserver-port=1\nonline-mode=true\n", "overrides/mcserv.json": `{"javaPath":"/malo"}`, "overrides/server.jar": "malo", "overrides/mcserv.pid": "1"})
	d := filepath.Join(root(), "uno")
	if _, err := createFromPack(ctx, d, cfg, src, nop); err != nil {
		t.Fatal(err)
	}
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(d, n)); return string(b) }
	c, err := tryCfg(d)
	if err != nil || c.Kind != "fabric" || c.Version != "1.21.11" || c.Java != 21 || c.Port != 25700 || !c.Offline || c.JavaPath != "" {
		t.Errorf("%+v %v", c, err)
	}
	if read("server.jar") != jar.String() || read("mods/a-1.jar") != "a1" || !strings.Contains(read("config/x.json"), "abc") || !strings.Contains(read("server.properties"), "motd=hola") || read("mods/raro _.jar") != "propio" {
		t.Error("contenido incorrecto")
	}
	for _, n := range []string{"mods/cliente.jar", "options.txt", "mcserv.pid", modStage, packIndex} {
		if _, err := os.Lstat(filepath.Join(d, n)); err == nil {
			t.Errorf("sobra %s", n)
		}
	}
	if !strings.Contains(strings.Join(asked, " "), "/versions/loader/1.21.11/0.18.0/") {
		t.Error("no usó la versión de Fabric del modpack")
	}

	put(t, d, "mods/b-1.jar.disabled", "b1")
	out := filepath.Join(t.TempDir(), "s.mrpack")
	warn, err := exportPack(ctx, d, c, out, true, nop)
	if err != nil || len(warn) != 1 || !strings.Contains(warn[0], "raro _.jar") {
		t.Fatalf("%v %v", warn, err)
	}
	p, err := readPack(out)
	if err != nil || len(p.Files) != 1 || p.Files[0].Path != "mods/a-1.jar" || p.Dependencies["fabric-loader"] != "0.18.0" {
		t.Errorf("%+v %v", p, err)
	}
	x := t.TempDir()
	if err := unzip(out, x); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(x, "overrides/config/x.json")); strings.Contains(string(b), "abc") || len(b) == 0 {
		t.Errorf("config: %q", b)
	}

	good := file("mods/a-1.jar", "required", ts.URL+"/a1")
	for name, idx := range map[string]any{
		"forge":     index(map[string]string{"minecraft": "1.21.11", "forge": "1"}, good),
		"ruta":      index(fab, file("../../x.jar", "required", ts.URL+"/a1")),
		"windows":   index(fab, file(`..\x.jar`, "required", ts.URL+"/a1")),
		"host":      index(fab, file("mods/a.jar", "required", "https://malo.example/a1")),
		"no es 1":   map[string]any{"formatVersion": 2},
		"contenido": index(fab, file("mods/a.jar", "required", ts.URL+"/meta")),
	} {
		if _, err := createFromPack(ctx, filepath.Join(root(), "malo"), cfg, mrpack(t, idx, nil), nop); err == nil {
			t.Errorf("aceptó %s", name)
		}
	}
	if _, err := createFromPack(ctx, d, cfg, src, nop); err == nil {
		t.Error("pisó un servidor existente")
	}
	if ents, _ := os.ReadDir(root()); len(ents) != 1 {
		t.Errorf("quedaron restos: %v", ents)
	}
}
