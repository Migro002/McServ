package main

// Lo que en Windows se hace distinto. No hay tuberías con nombre ni SIGTERM, así que cada
// servidor tiene un proceso anfitrión que sostiene la consola de java y recibe los comandos
// por un puerto local protegido con un código.

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	hostCmd         = "__host"
	detachedProcess = 0x00000008
	noWindow        = 0x08000000
	belowNormal     = 0x00004000
	queryLimited    = 0x1000
	stillActive     = 259
)

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	lockFileEx   = kernel32.NewProc("LockFileEx")
	diskFree     = kernel32.NewProc("GetDiskFreeSpaceExW")
	memoryInfo   = kernel32.NewProc("K32GetProcessMemoryInfo")
	memoryStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	reservedRe   = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
)

func osValidName(n string) bool {
	return !strings.ContainsAny(n, `:*?"<>|`) && !strings.HasSuffix(n, " ") && !reservedRe.MatchString(n)
}

func dataHome() string {
	for _, k := range []string{"XDG_DATA_HOME", "LOCALAPPDATA"} {
		if d := os.Getenv(k); d != "" {
			return d
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		die(err)
	}
	return filepath.Join(home, "AppData", "Local")
}

// launch crea el anfitrión y espera a que confirme que java arrancó.
func launch(d, java string, args []string, low bool) (int, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	p := exec.Command(exe, append([]string{hostCmd, d, strconv.FormatBool(low), java}, args...)...)
	p.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
	out, err := p.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := p.Start(); err != nil {
		return 0, err
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil {
		return pid, p.Process.Release()
	}
	p.Wait()
	if line == "" {
		line = "el proceso de la consola no respondió"
	}
	return 0, errors.New(strings.TrimSpace(line))
}

// host vive mientras viva el servidor. Responde a launch con el PID o con el error.
func host(args []string) {
	if len(args) < 3 {
		os.Exit(2)
	}
	d, low, java := args[0], args[1] == "true", args[2]
	log, err := os.OpenFile(filepath.Join(d, "latest.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	check := func(err error) {
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
	}
	check(err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
	key := make([]byte, 16)
	rand.Read(key)
	token := hex.EncodeToString(key)

	p := exec.Command(java, args[3:]...)
	p.Dir, p.Stdout, p.Stderr = d, log, log
	flags := uint32(noWindow)
	if low {
		flags |= belowNormal
	}
	p.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
	in, err := p.StdinPipe()
	check(err)
	check(p.Start())
	console := filepath.Join(d, "console.port")
	err = writeAtomic(console, []byte(ln.Addr().String()+"\n"+token+"\n"), 0o600)
	if err == nil {
		err = os.WriteFile(filepath.Join(d, "mcserv.pid"), []byte(strconv.Itoa(p.Process.Pid)), 0o644)
	}
	if err != nil {
		p.Process.Kill() // aún no ha cargado nada: mejor que dejar un servidor sin control
		check(err)
	}
	fmt.Println(p.Process.Pid)
	os.Stdout.Close()

	go serveConsole(ln, token, in)
	p.Wait()
	os.Remove(console)
}

func serveConsole(ln net.Listener, token string, in io.Writer) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		r := bufio.NewReader(io.LimitReader(c, 1<<16))
		if got, _ := r.ReadString('\n'); got == token+"\n" {
			if line, err := r.ReadString('\n'); err == nil {
				if _, err := io.WriteString(in, line); err == nil {
					io.WriteString(c, "ok\n")
				}
			}
		}
		c.Close()
	}
}

func writeConsole(d, line string) error {
	gone := fmt.Errorf("se perdió la consola de este servidor")
	b, err := os.ReadFile(filepath.Join(d, "console.port"))
	f := strings.Fields(string(b))
	if err != nil || len(f) != 2 || !strings.HasPrefix(f[0], "127.0.0.1:") {
		return gone
	}
	c, err := net.DialTimeout("tcp", f[0], 2*time.Second)
	if err != nil {
		return gone
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "%s\n%s\n", f[1], line)
	if r, _ := bufio.NewReader(c).ReadString('\n'); r != "ok\n" {
		return gone
	}
	return nil
}

// En Windows no hay SIGTERM: el apagado limpio es el comando stop. Nunca se mata el proceso.
func requestStop(d string, _ int) error { return writeConsole(d, "stop") }

func openProcess(pid int) (syscall.Handle, error) {
	return syscall.OpenProcess(queryLimited, false, uint32(pid))
}

// alive descarta un PID reutilizado: el java del servidor nació antes de escribir mcserv.pid.
func alive(d string, pid int) bool {
	h, err := openProcess(pid)
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return false
	}
	var born, exit, kern, user syscall.Filetime
	st, err := os.Stat(filepath.Join(d, "mcserv.pid"))
	if err != nil || syscall.GetProcessTimes(h, &born, &exit, &kern, &user) != nil {
		return false
	}
	return !time.Unix(0, born.Nanoseconds()).After(st.ModTime().Add(2 * time.Second))
}

func lock(d string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(d, ".mcserv.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ov syscall.Overlapped
	// 3 = exclusivo y sin esperar
	if ok, _, _ := lockFileEx.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&ov))); ok == 0 {
		f.Close()
		return nil, fmt.Errorf("hay otra operación en curso en este servidor")
	}
	return func() { f.Close() }, nil
}

func procStats(pid int) (busy time.Duration, rss int64, ok bool) {
	h, err := openProcess(pid)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(h)
	var born, exit, kern, user syscall.Filetime
	if syscall.GetProcessTimes(h, &born, &exit, &kern, &user) != nil {
		return
	}
	ticks := func(t syscall.Filetime) int64 { return int64(t.HighDateTime)<<32 | int64(t.LowDateTime) }
	var m struct {
		cb, faults uint32
		peakWS, ws uintptr
		rest       [6]uintptr
	}
	m.cb = uint32(unsafe.Sizeof(m))
	memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.cb))
	return time.Duration(ticks(kern)+ticks(user)) * 100, int64(m.ws), true
}

func totalMemory() int64 {
	var m struct {
		length, load uint32
		total        uint64
		rest         [6]uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	memoryStatus.Call(uintptr(unsafe.Pointer(&m)))
	return int64(m.total)
}

func freeSpace(dir string) (int64, bool) {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var free int64
	ok, _, _ := diskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0)
	return free, ok != 0
}

func fileID(f *os.File, _ os.FileInfo) uint64 {
	var i syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &i) != nil {
		return 0
	}
	return uint64(i.FileIndexHigh)<<32 | uint64(i.FileIndexLow)
}

func detach(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func javaDirs() (dirs []string) {
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA") + `\Programs`} {
		for _, vendor := range []string{"Java", "Eclipse Adoptium", "Microsoft", "Zulu"} {
			dirs = append(dirs, filepath.Join(base, vendor, "*"))
		}
	}
	return
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
}

func openPath(p string) error {
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return detach(exec.Command("notepad.exe", p)) // .properties no suele tener programa asociado
	}
	return detach(exec.Command("explorer.exe", p))
}

func openBrowser() {
	detach(exec.Command("rundll32", "url.dll,FileProtocolHandler", "http://"+uiAddr))
}

// powershell recibe los datos por variables de entorno para que una ruta nunca se ejecute como código.
func powershell(script string, env ...string) (string, error) {
	cmd := exec.Command("powershell", "-NoProfile", "-STA", "-Command", "[Console]::OutputEncoding=[Text.Encoding]::UTF8;"+script)
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func pickPath(save bool, suggest, ext string) (string, error) {
	kind := "OpenFileDialog"
	if save {
		kind = "SaveFileDialog"
	}
	out, err := powershell("Add-Type -AssemblyName System.Windows.Forms;$f=New-Object System.Windows.Forms."+kind+
		";$f.Filter='*.'+$env:MCEXT+'|*.'+$env:MCEXT;$f.InitialDirectory=$env:MCDIR;$f.FileName=$env:MCFILE;if($f.ShowDialog() -eq 'OK'){$f.FileName}",
		"MCEXT="+ext, "MCDIR="+filepath.Dir(suggest), "MCFILE="+strings.TrimPrefix(filepath.Base(suggest), `\`))
	if err != nil {
		return "", errors.New("no pude abrir el diálogo: escribe la ruta a mano")
	}
	return out, nil
}

// installLauncher crea el acceso directo del menú Inicio.
func installLauncher(exe, _ string) error {
	lnk := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "mcserv.lnk")
	_, err := powershell("$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:MCLNK);$s.TargetPath=$env:MCEXE;$s.Save()",
		"MCLNK="+lnk, "MCEXE="+exe)
	return err
}
