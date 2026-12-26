package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Con esta variable el binario de pruebas hace de mcserv, para probar órdenes que terminan el proceso.
func TestMain(m *testing.M) {
	if os.Getenv("MCSERV_AS_APP") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestFailedCreateFreesName(t *testing.T) {
	data := t.TempDir()
	c := exec.Command(os.Args[0], "create", "uno", "-eula")
	c.Env = append(os.Environ(), "MCSERV_AS_APP=1", "XDG_DATA_HOME="+data, "HTTPS_PROXY=http://127.0.0.1:1")
	if out, err := c.CombinedOutput(); err == nil {
		t.Fatalf("debía fallar sin red: %s", out)
	}
	if _, err := os.Stat(filepath.Join(data, "mcserv", "uno")); err == nil {
		t.Error("quedó la carpeta: el nombre sigue ocupado")
	}
}

func TestLog4jArgs(t *testing.T) {
	for _, c := range []struct {
		kind, version string
		file          bool
	}{
		{"", "1.7", true}, {"", "1.16.5", true}, {"fabric", "1.16.5", true}, {"", "", true},
		{"", "1.17", false}, {"", "1.18", false}, {"", "26.1", false}, {"paper", "1.16.5", false},
	} {
		d := t.TempDir()
		args, err := log4jArgs(d, Config{Kind: c.kind, Version: c.version})
		if err != nil || args[0] != "-Dlog4j2.formatMsgNoLookups=true" {
			t.Errorf("%+v: %v %v", c, args, err)
		}
		_, e := os.Stat(filepath.Join(d, log4jFile))
		if (e == nil) != c.file || (len(args) == 2) != c.file {
			t.Errorf("%+v: %v, archivo %v", c, args, e == nil)
		}
	}
}

func TestJavaLauncherSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("usa un script de shell")
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("JAVA_HOME", "")
	b := t.TempDir()
	put(t, b, "mise", "#!/bin/sh\n[ \"${0##*/}\" = java ] && echo '    java.version = 99.0.1' >&2\n")
	os.Chmod(filepath.Join(b, "mise"), 0o755)
	link := filepath.Join(b, "java")
	if err := os.Symlink("mise", link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", b)
	found, onPath := detectJava()
	if got, err := pickJava(99, "", found, onPath); got != link || onPath != link {
		t.Errorf("%q %q %v", got, onPath, err)
	}
}

func TestPickJavaPrefers64bit(t *testing.T) {
	old := javaRT{Path: "/8-32", Major: 8, Arch: "x86"}
	j17 := javaRT{Path: "/17-32", Major: 17, Arch: "x86"}
	for _, c := range []struct {
		need  int
		found []javaRT
		want  string
	}{
		{8, []javaRT{old, {Path: "/8-64", Major: 8, Arch: "amd64"}}, "/8-64"},
		{8, []javaRT{{Path: "/21", Major: 21, Arch: "amd64"}, old}, "/8-32"}, // solo hay un 8: sigue siendo el que vale
		{17, []javaRT{{Path: "/21", Major: 21, Arch: "amd64"}, j17}, "/21"},
		{21, []javaRT{{Path: "/8-64", Major: 8, Arch: "amd64"}, {Path: "/21-32", Major: 21, Arch: "x86"}}, "/21-32"},
	} {
		if got, err := pickJava(c.need, "", c.found, "/8-32"); got != c.want {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
	if got, _ := pickJava(8, "/8-32", []javaRT{old, {Path: "/8-64", Major: 8}}, ""); got != "/8-32" {
		t.Errorf("elegido a mano se respeta: %q", got)
	}
}

func TestImportRejectsOwnParent(t *testing.T) {
	base := t.TempDir()
	d := filepath.Join(base, "uno")
	put(t, d, "world/level.dat", "x")
	for _, src := range []string{d, base, d + string(os.PathSeparator)} {
		if err := tryImportWorld(d, src); err == nil || !strings.Contains(err.Error(), "contiene") {
			t.Errorf("%s: %.200v", src, err)
		}
	}
	if err := tryImportWorld(d, filepath.Join(d, "world")); err != nil { // su propio mundo sí se puede
		t.Error(err)
	}
}

func TestImportPaperDimensions(t *testing.T) {
	src := t.TempDir()
	for _, p := range []string{"casa/level.dat", "casa_nether/level.dat", "casa_nether/DIM-1/r", "casa_the_end/DIM1/r"} {
		put(t, src, p, "NUEVO")
	}
	for _, from := range []string{src, filepath.Join(src, "casa"), filepath.Join(src, "casa") + "/"} { // la carpeta que los contiene o el mundo mismo
		d := t.TempDir()
		for _, p := range []string{"world/level.dat", "world_nether/DIM-1/r", "world_the_end/DIM1/r"} {
			put(t, d, p, "VIEJO")
		}
		if err := tryImportWorld(d, from); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"world", "world_nether", "world_the_end"} {
			f := map[string]string{"world": "level.dat", "world_nether": "DIM-1/r", "world_the_end": "DIM1/r"}[p]
			if b, _ := os.ReadFile(filepath.Join(d, p, f)); string(b) != "NUEVO" {
				t.Errorf("%s: %s = %q", from, p, b)
			}
		}
		// importar la copia devuelve el mundo viejo con su Nether y su End
		baks, _ := filepath.Glob(filepath.Join(d, "world.bak-*", "level.dat"))
		if len(baks) != 1 {
			t.Fatalf("%s: copias %v", from, baks)
		}
		back := t.TempDir()
		if err := tryImportWorld(back, filepath.Dir(baks[0])); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"world/level.dat", "world_nether/DIM-1/r", "world_the_end/DIM1/r"} {
			if b, _ := os.ReadFile(filepath.Join(back, p)); string(b) != "VIEJO" {
				t.Errorf("%s: al restaurar, %s = %q", from, p, b)
			}
		}
	}
	// un mundo sin dimensiones aparte no hereda el Nether viejo
	d, plain := t.TempDir(), t.TempDir()
	put(t, d, "world/level.dat", "VIEJO")
	put(t, d, "world_nether/DIM-1/r", "VIEJO")
	put(t, plain, "level.dat", "NUEVO")
	if err := tryImportWorld(d, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "world_nether")); err == nil {
		t.Error("quedó el Nether del mundo anterior")
	}
}

func TestRedactNumericPasswords(t *testing.T) {
	in := "rcon.password=123456\nsecret: -5\n\"password\": 1234,\ntoken=123456\napi-key: 42\nwebhook: 7\nmax-tokens=100\nminPasswordLength: 5\nuse-password: true\n"
	want := "rcon.password=\nsecret:\n\"password\":\ntoken=\napi-key:\nwebhook:\nmax-tokens=100\nminPasswordLength: 5\nuse-password: true\n"
	if got := string(redact("a.yml", []byte(in))); got != want {
		t.Errorf("%q", got)
	}
	if got := string(redact("a.json", []byte(`{"n":1,"db":{"password":"a\"b","x":"y"},"apiKey" : "k"}`))); got != `{"n":1,"db":{"password":"","x":"y"},"apiKey" : ""}` {
		t.Errorf("json en una línea: %s", got)
	}
	if got := string(redact("a.json", []byte("  \"password\": 1234,\n"))); got != "  \"password\": \"\",\n" {
		t.Errorf("%q", got)
	}
}

func TestBackupsWithBrackets(t *testing.T) {
	d := filepath.Join(t.TempDir(), "amigos [mods]")
	now := time.Now()
	for _, ago := range []time.Duration{20 * time.Minute, 10 * time.Minute} {
		put(t, d, "respaldos/Alex/"+now.Add(-ago).Format(stampFmt)+"-leave.dat", "x")
	}
	if n := len(backups(d, "Alex")); n != 2 {
		t.Errorf("lista %d", n)
	}
	sweep(d, now)
	if n := len(backups(d, "Alex")); n != 1 {
		t.Errorf("tras limpiar quedan %d", n)
	}
}
