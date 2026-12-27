//go:build !windows

package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed icon.svg
var iconSVG string

const hostCmd = "__host" // solo lo usa Windows

func host([]string) {}

func osValidName(string) bool { return true }

func dataHome() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		die(err)
	}
	return filepath.Join(home, ".local", "share")
}

// launch arranca java. Su consola es una tubería con nombre que la interfaz escribe; se abre
// en lectura y escritura para que java no vea fin de archivo cuando nadie escribe.
func launch(d, java string, args []string, low bool) (int, error) {
	log, err := os.OpenFile(filepath.Join(d, "latest.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer log.Close()
	fifo := filepath.Join(d, "console.in")
	os.Remove(fifo)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		return 0, err
	}
	in, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	p := exec.Command(java, args...)
	if low { // nice se convierte en java: mismo PID, y todos sus hilos nacen ya con menos prioridad
		p = exec.Command("nice", append([]string{"-n", "10", java}, args...)...)
	}
	p.Dir, p.Stdin, p.Stdout, p.Stderr = d, in, log, log
	p.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // sigue vivo al cerrar la terminal
	if err := p.Start(); err != nil {
		return 0, err
	}
	if low {
		// en Linux cada sesión puede ir en su propio grupo de reparto, donde nice solo cuenta por dentro
		os.WriteFile(fmt.Sprintf("/proc/%d/autogroup", p.Process.Pid), []byte("10"), 0)
	}
	return p.Process.Pid, os.WriteFile(filepath.Join(d, "mcserv.pid"), []byte(strconv.Itoa(p.Process.Pid)), 0o644)
}

func writeConsole(d, line string) error {
	f, err := os.OpenFile(filepath.Join(d, "console.in"), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("este servidor no tiene consola: apágalo y vuelve a encenderlo")
	}
	defer f.Close()
	_, err = f.WriteString(line + "\n")
	return err
}

func requestStop(_ string, pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// alive comprueba que el PID siga siendo el java de este servidor: tras un reinicio
// del equipo el número puede pertenecer a otro proceso.
func alive(d string, pid int) bool {
	if pid <= 1 || syscall.Kill(pid, 0) != nil {
		return false
	}
	cwd, err := os.Stat(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return errors.Is(err, fs.ErrPermission) // un zombi no tiene cwd
	}
	st, err := os.Stat(d)
	return err == nil && os.SameFile(cwd, st)
}

// lock impide dos operaciones a la vez sobre un servidor, también entre procesos.
func lock(d string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(d, ".mcserv.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("hay otra operación en curso en este servidor")
	}
	return func() { f.Close() }, nil
}

func procStats(pid int) (busy time.Duration, rss int64, ok bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(f) < 22 {
		return
	}
	u, _ := strconv.ParseInt(f[11], 10, 64)
	s, _ := strconv.ParseInt(f[12], 10, 64)
	pages, _ := strconv.ParseInt(f[21], 10, 64)
	return time.Duration(u+s) * 10 * time.Millisecond, pages * int64(os.Getpagesize()), true // USER_HZ=100
}

func fileID(_ *os.File, st os.FileInfo) uint64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return s.Ino
	}
	return 0
}

func totalMemory() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	f := strings.Fields(string(b)) // "MemTotal: N kB"
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.ParseInt(f[1], 10, 64)
	return n << 10
}

func freeSpace(dir string) (int64, bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(dir, &s) != nil {
		return 0, false
	}
	return int64(s.Bavail) * int64(s.Bsize), true
}

func javaDirs() []string { return []string{"/usr/lib/jvm/*", "/usr/lib64/jvm/*"} }

func hideWindow(*exec.Cmd) {}

// start sin esperar, recogiendo el proceso para no dejar zombis.
func detach(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func openPath(p string) error { return detach(exec.Command("xdg-open", p)) }

func openBrowser() { openPath("http://" + uiAddr) } // sin xdg-open basta abrir la URL a mano

// pickPath abre el diálogo nativo (KDE o GTK). "" si se cancela.
func pickPath(save bool, suggest, ext string) (string, error) {
	var cmd *exec.Cmd
	if p, err := exec.LookPath("kdialog"); err == nil {
		op := "--getopenfilename"
		if save {
			op = "--getsavefilename"
		}
		cmd = exec.Command(p, op, suggest, "*."+ext)
	} else if p, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--filename=" + suggest}
		if save {
			args = append(args, "--save")
		}
		cmd = exec.Command(p, args...)
	} else {
		return "", errors.New("no encontré kdialog ni zenity: escribe la ruta a mano")
	}
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out)), nil
}

// installLauncher deja mcserv en el menú de aplicaciones, con icono, para abrirla con un clic.
func installLauncher(exe, data string) error {
	icon := filepath.Join(data, "icons", "hicolor", "scalable", "apps", "mcserv.svg")
	entry := filepath.Join(data, "applications", "mcserv.desktop")
	for _, p := range []string{icon, entry} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(icon, []byte(iconSVG), 0o644); err != nil {
		return err
	}
	return os.WriteFile(entry, []byte(fmt.Sprintf("[Desktop Entry]\nType=Application\nName=mcserv\nComment=Servidores de Minecraft\nExec=%q ui\nIcon=%s\nTerminal=false\nCategories=Game;\n", exe, icon)), 0o755)
}
