package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRequiredAndPickJava(t *testing.T) {
	for v, want := range map[string]int{"1.8.9": 8, "1.16.5": 8, "1.17": 17, "1.20.4": 17, "1.20.5": 21, "1.21.11": 21, "26.1.2": 25, "": 0} {
		if got := requiredJava(v); got != want {
			t.Errorf("%q: %d, quería %d", v, got, want)
		}
	}
	found := []javaRT{{Path: "/25", Major: 25}, {Path: "/21", Major: 21}, {Path: "/8", Major: 8}}
	for _, c := range []struct {
		need           int
		pinned, onPath string
		want           string
	}{
		{21, "", "/25", "/25"}, // el del PATH sirve: no se cambia
		{21, "", "/8", "/21"},
		{8, "", "/25", "/8"}, // versión vieja: exacto
		{17, "", "", "/21"},  // el más bajo que sirve
		{0, "", "/25", "/25"},
		{21, "/25", "/8", "/25"},
		{25, "/21", "/25", ""},             // elegido demasiado antiguo
		{21, "/tmp/cualquiera", "/25", ""}, // ruta no detectada: nunca se ejecuta
		{30, "", "/25", ""},
	} {
		if got, err := pickJava(c.need, c.pinned, found, c.onPath); got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
}

// tgz arma un paquete con la forma de Temurin; el java es un script que solo dice su versión.
func tgz(t *testing.T, extra ...tar.Header) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	script := "#!/bin/sh\necho '    java.version = 21.0.9' >&2\n"
	w.WriteHeader(&tar.Header{Name: "jdk-21/bin/java", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(script))})
	w.Write([]byte(script))
	for _, h := range extra {
		w.WriteHeader(&h)
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

func TestUntarRejectsEscapes(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "../fuera", Typeflag: tar.TypeReg},
		{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "../../etc"},
		{Name: "b", Typeflag: tar.TypeSymlink, Linkname: "/etc"},
	} {
		src := filepath.Join(t.TempDir(), "x.tgz")
		os.WriteFile(src, tgz(t, h), 0o644)
		if err := untar(src, t.TempDir()); err == nil {
			t.Errorf("debió rechazar %+v", h.Name+" "+h.Linkname)
		}
	}
}

func TestInstallAndRemoveJava(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("el java falso es un script de sh")
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("JAVA_HOME", "")
	pkg := tgz(t)
	sum := fmt.Sprintf("%x", sha256.Sum256(pkg))
	var ranged string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/pkg.tar.gz" {
			ranged = r.Header.Get("Range")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(pkg))
			return
		}
		fmt.Fprintf(w, `[{"release_name":"jdk-21","binary":{"package":{"name":"pkg.tar.gz","link":"%s/pkg.tar.gz","checksum":"%s","size":%d}}}]`, srv.URL, sum, len(pkg))
	}))
	defer srv.Close()
	oldAPI, oldOK := adoptiumAPI, javaLinkOK
	adoptiumAPI = srv.URL
	defer func() { adoptiumAPI, javaLinkOK = oldAPI, oldOK }()

	if err := installJava(context.Background(), 21, func(int64, int64) {}); err == nil {
		t.Error("un enlace fuera de github debe rechazarse")
	}
	javaLinkOK = func(*url.URL) bool { return true }

	// reanuda lo que había
	dl := filepath.Join(javaRoot(), ".dl")
	os.MkdirAll(dl, 0o755)
	os.WriteFile(filepath.Join(dl, "pkg.tar.gz.part"), pkg[:10], 0o600)
	if err := installJava(context.Background(), 21, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if ranged != "bytes=10-" {
		t.Error("no reanudó:", ranged)
	}
	found, _ := detectJava()
	ok := false
	for _, j := range found {
		ok = ok || j.Managed && j.Major == 21 && j.Release == "jdk-21"
	}
	if !ok {
		t.Fatalf("no lo detecta: %+v", found)
	}

	// un hash que no coincide no instala nada ni deja restos
	sum = fmt.Sprintf("%064d", 0)
	if err := installJava(context.Background(), 21, func(int64, int64) {}); err == nil {
		t.Error("aceptó un hash falso")
	}
	if left, _ := os.ReadDir(dl); len(left) != 0 {
		t.Error("quedaron restos:", left)
	}
	if err := removeJava(21); err != nil {
		t.Fatal(err)
	}
	if err := removeJava(17); err == nil {
		t.Error("borrar lo que mcserv no instaló debe fallar")
	}
}

// Cancelar a media descarga conserva lo bajado para reanudarlo después.
func TestCancelKeepsPart(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(data[:len(data)/2])
		w.(http.Flusher).Flush()
		<-r.Context().Done() // el resto no llega nunca
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	dest := filepath.Join(t.TempDir(), "a")
	err := downloadVerified(ctx, srv.URL, dest, fmt.Sprintf("%x", sha256.Sum256(data)), int64(len(data)), func(int64, int64) { cancel() })
	st, e := os.Stat(dest + ".part")
	if !errors.Is(err, context.Canceled) || e != nil || st.Size() == 0 {
		t.Fatal(err, e)
	}
	if _, e := os.Stat(dest); e == nil {
		t.Error("no debe quedar el archivo final")
	}
}
