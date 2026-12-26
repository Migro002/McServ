//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Consola de verdad: un "java" falso que responde a lo que le llega por stdin.
func TestConsole(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "java"), []byte("#!/bin/sh\necho listo\nwhile read l; do echo \"recibido:$l\"; done\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	d := t.TempDir()
	if err := sendCmd(d, "say hola"); err == nil {
		t.Errorf("con el servidor apagado debía fallar")
	}
	os.WriteFile(filepath.Join(d, "server.jar"), []byte("x"), 0o644)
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

func TestAliveChecksFolder(t *testing.T) {
	if alive(t.TempDir(), os.Getpid()) {
		t.Error("un PID de otra carpeta no es este servidor")
	}
}

// Si falla un movimiento a mitad, el servidor conserva su mundo.
func TestImportRollback(t *testing.T) {
	d, src := t.TempDir(), t.TempDir()
	for _, p := range []string{"world/level.dat", "world_nether/DIM-1/r"} {
		put(t, d, p, "VIEJO")
	}
	for _, p := range []string{"casa/level.dat", "casa_nether/DIM-1/r", "casa_the_end/DIM1/r"} {
		put(t, src, p, "NUEVO")
	}
	// un enlace roto ocupa el sitio del End: el último movimiento falla
	if err := os.Symlink("no-existe", filepath.Join(d, "world_the_end")); err != nil {
		t.Fatal(err)
	}
	if err := tryImportWorld(d, src); err == nil {
		t.Fatal("tenía que fallar")
	}
	for _, p := range []string{"world/level.dat", "world_nether/DIM-1/r"} {
		if b, _ := os.ReadFile(filepath.Join(d, p)); string(b) != "VIEJO" {
			t.Errorf("%s = %q", p, b)
		}
	}
}
