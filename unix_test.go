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

// fakeServer arranca un servidor falso que ejecuta script por cada línea ($l) que recibe.
func fakeServer(t *testing.T, kind, script string) string {
	d, bin := t.TempDir(), t.TempDir()
	sh := "#!/bin/sh\necho '[12:00:00 INFO]: Done (1s)! For help'\nwhile read l; do echo \"$l\" >> recibido\ncase \"$l\" in\n" + script + "\nesac; done\n"
	os.WriteFile(filepath.Join(bin, "java"), []byte(sh), 0o755)
	os.WriteFile(filepath.Join(d, bedrockExe()), []byte(sh), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	put(t, d, "server.jar", "x")
	put(t, d, "mcserv.json", `{"ram":"1G","port":25599,"kind":"`+kind+`"}`)
	start(d, loadCfg(d))
	pid, up := pidOf(d)
	if !up {
		t.Fatal("no arrancó")
	}
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	waitFor(t, "que esté listo", func() bool { s, _, _ := status(d); return s == stUp })
	return d
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("no llegó: " + what)
}

// Con el servidor encendido se copia lo que guardó al pedírselo, y vuelve a guardar solo al terminar.
func TestCopyRunningJava(t *testing.T) {
	d := fakeServer(t, "", `save-all*) sleep .3; echo nuevo > world/level.dat; echo '[12:00:01 INFO]: <Ana> Saved the game'; echo '[12:00:01 INFO]: Saved the game';;`)
	put(t, d, "world/level.dat", "viejo")
	file, err := copyWorld(d)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "save-on", func() bool { return read(d, "recibido") == "save-off\nsave-all flush\nsave-on\n" })
	if err := restoreWorld(d, file); err == nil {
		t.Error("restaurar con el servidor encendido debía fallar")
	}
	if _, err := os.Stat(filepath.Join(d, ".import-tmp")); err == nil {
		t.Error("quedaron restos")
	}
	out := t.TempDir()
	if err := unzip(filepath.Join(d, copiesDir, file), out); err != nil || read(out, "world/level.dat") != "nuevo\n" {
		t.Errorf("la copia no lleva lo último: %q %v", read(out, "world/level.dat"), err)
	}
}

// Si Minecraft no puede guardar no queda copia, y el guardado automático se reanuda.
func TestCopyRunningFails(t *testing.T) {
	d := fakeServer(t, "", `save-all*) echo '[12:00:01 INFO]: Unable to save the game (is there enough disk space?)';;`)
	put(t, d, "world/level.dat", "x")
	put(t, d, copiesDir+"/20200101-000000.zip", "x")
	if _, err := copyWorld(d); err == nil {
		t.Fatal("tenía que fallar")
	}
	waitFor(t, "save-on", func() bool { return strings.HasSuffix(read(d, "recibido"), "save-on\n") })
	if ents, _ := os.ReadDir(filepath.Join(d, copiesDir)); len(ents) != 1 {
		t.Errorf("debía quedar solo la copia anterior: %v", ents)
	}
}

func TestCopyRunningBedrock(t *testing.T) {
	d := fakeServer(t, bedrock, `"save query") if [ -e pedido ]; then echo '[2026-12-27 22:14:38:369 INFO] Data saved. Files are now ready to be copied.'; echo 'world/db/CURRENT:3, world/level.dat:5'
else touch pedido; echo '[2026-12-27 22:14:38:359 ERROR] A previous save has not been completed.'; fi;;`)
	put(t, d, "worlds/world/level.dat", "bueno")
	put(t, d, "worlds/world/db/CURRENT", "abcPOSTERIOR")
	put(t, d, "worlds/world/db/nuevo.log", "posterior")
	file, err := copyWorld(d)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "save resume", func() bool { return read(d, "recibido") == "save hold\nsave query\nsave query\nsave resume\n" })
	out := t.TempDir()
	if err := unzip(filepath.Join(d, copiesDir, file), out); err != nil || read(out, "world/db/CURRENT") != "abc" || read(out, "world/level.dat") != "bueno" {
		t.Errorf("copia: %q %v", read(out, "world/db/CURRENT"), err)
	}
	if _, err := os.Stat(filepath.Join(out, "world/db/nuevo.log")); err == nil {
		t.Error("copió un archivo que Bedrock no dio por guardado")
	}
}

// Una copia cortada deja un .part: se borra y se reanuda el guardado, pero no mientras siga en marcha.
func TestHealCopy(t *testing.T) {
	d := fakeServer(t, "", `x) ;;`)
	part := copiesDir + "/20200101-000000.zip.1.part"
	put(t, d, part, "x")
	unlock, err := lock(d)
	if err != nil {
		t.Fatal(err)
	}
	healCopy(d, Config{})
	if read(d, part) == "" {
		t.Error("borró una copia en marcha")
	}
	unlock()
	healCopy(d, Config{})
	if read(d, part) != "" {
		t.Error("no borró los restos")
	}
	waitFor(t, "save-on", func() bool { return read(d, "recibido") == "save-on\n" })
}
