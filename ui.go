package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed LICENSE LICENSE-lucide.txt
var licenses embed.FS // las dos piden acompañar a cada copia del programa

//go:embed index.html
var page string

const uiAddr = "127.0.0.1:7878"

// La UI reutiliza la CLI (se ejecuta a sí misma) para no duplicar validaciones. Además así java
// queda como hijo del proceso `start`, que termina, y nunca como zombi de la UI.
func runSelf(args ...string) (string, error) {
	exe, _ := os.Executable()
	out, err := exec.Command(exe, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func lanIP() string {
	c, err := net.Dial("udp", "192.0.2.1:9") // no envía nada: solo averigua por qué interfaz saldría
	if err != nil {
		return "127.0.0.1"
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String()
}

var jarRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+\-() \[\]]{0,150}\.jar$`)

func validJar(n string) bool { return jarRe.MatchString(n) }

type modFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func listMods(d string, c Config) []modFile {
	files := []modFile{}
	if c.ModsDir() == "" {
		return files
	}
	ents, _ := os.ReadDir(filepath.Join(d, c.ModsDir()))
	for _, e := range ents {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && validMod(e.Name()) {
			files = append(files, modFile{e.Name(), info.Size()})
		}
	}
	return files
}

var errVanilla = errors.New("este servidor es vanilla y no carga mods ni plugins: crea uno Paper o Purpur (plugins), o Fabric, Quilt, Forge o NeoForge (mods)")

func addMod(d string, c Config, filename string, r io.Reader) error {
	if c.ModsDir() == "" {
		return errVanilla
	}
	if !validJar(filename) {
		return fmt.Errorf("%q no es un .jar con nombre válido", filename)
	}
	dst := filepath.Join(d, c.ModsDir(), filename)
	if err := writeFile(dst+".part", r); err != nil {
		os.Remove(dst + ".part")
		return err
	}
	return os.Rename(dst+".part", dst)
}

// srv valida el nombre y devuelve la carpeta y la configuración del servidor.
func srv(w http.ResponseWriter, name string) (string, Config, bool) {
	if !validName(name) {
		http.Error(w, "nombre inválido", http.StatusBadRequest)
		return "", Config{}, false
	}
	d := filepath.Join(root(), name)
	c, err := tryCfg(d)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return "", Config{}, false
	}
	return d, c, true
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(v) != nil {
		http.Error(w, "petición inválida", http.StatusBadRequest)
		return false
	}
	return true
}

// openLog guarda los errores (también los fallos internos de las rutas) en mcserv.log.
func openLog() {
	p := filepath.Join(root(), "mcserv.log")
	os.MkdirAll(root(), 0o755)
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		os.Rename(p, p+".1")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr)) // el archivo primero: sin ventana, Stderr no existe
	}
}

func ui() {
	ln, err := net.Listen("tcp", uiAddr)
	if err != nil { // ya hay una mcserv abierta: solo mostrarla
		openBrowser()
		return
	}
	if exe, err := os.Executable(); err == nil && !strings.HasPrefix(exe, os.TempDir()) { // no registrar un `go run`
		go installLauncher(exe, dataHome()) // en Windows tarda: no frenar el arranque
	}
	openLog()
	go watch()
	go idleWatch()
	go copyWatch()
	cleanStale()
	startGuest()

	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)                                                                 // frena a webs ajenas que intenten llamar a localhost
	hostOK := func(r *http.Request) bool { return r.Host == uiAddr || r.Host == "localhost:7878" } // anti DNS-rebinding
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !hostOK(r) || r.Header.Get("X-Token") != token {
				http.Error(w, "prohibido", http.StatusForbidden)
				return
			}
			h(w, r)
		}
	}
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json") // sin esto Go lo detecta como text/plain y la página lo recibe como texto
		json.NewEncoder(w).Encode(v)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || !hostOK(r) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, strings.NewReplacer("__TOKEN__", token, "__VERSION__", appVersion).Replace(page))
	})
	mux.HandleFunc("/licencias", func(w http.ResponseWriter, r *http.Request) {
		own, _ := licenses.ReadFile("LICENSE")
		icons, _ := licenses.ReadFile("LICENSE-lucide.txt")
		fmt.Fprintf(w, "mcserv\n\n%s\n\nIconos: Lucide\n\n%s", own, icons)
	})
	mux.HandleFunc("/api/list", guard(func(w http.ResponseWriter, r *http.Request) { reply(w, listRows()) }))
	mux.HandleFunc("/api/info", guard(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"ip": lanIP(), "os": runtime.GOOS, "memory": totalMemory(), "guestPort": guestPort, "guestErr": guestErr, "root": root()})
	}))
	mux.HandleFunc("/api/versions", guard(func(w http.ResponseWriter, r *http.Request) {
		ids, err := cachedVersions()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		reply(w, ids)
	}))
	mux.HandleFunc("/api/log", guard(func(w http.ResponseWriter, r *http.Request) {
		d, _, ok := srv(w, r.URL.Query().Get("name"))
		if !ok {
			return
		}
		from, err := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		if err != nil {
			from = -1
		}
		id, _ := strconv.ParseUint(r.URL.Query().Get("id"), 10, 64)
		b, next, newID, reset := logChunk(filepath.Join(d, "latest.out"), from, id)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Log-Pos", strconv.FormatInt(next, 10))
		w.Header().Set("X-Log-Id", strconv.FormatUint(newID, 10))
		w.Header().Set("X-Log-Reset", strconv.FormatBool(reset))
		w.Write(b)
	}))
	copyRoutes(mux, guard, reply)
	extraRoutes(mux, guard, reply)
	javaRoutes(mux, guard, reply)
	settingsRoutes(mux, guard, reply)
	modRoutes(mux, guard, reply)
	packRoutes(mux, guard, reply)
	mux.HandleFunc("/api/run", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Cmd, Name, RAM, Version, Path, Kind, Seed, World string
			Port, IdleStop, Geyser                           int
			CopyEvery, CopyKeep                              *int // sin ellos, "set" no los cambia
			Eula, Offline, Gaming, Structures, Hardcore      bool
		}
		if !readBody(w, r, &q) {
			return
		}
		if !validName(q.Name) {
			http.Error(w, "nombre inválido", http.StatusBadRequest)
			return
		}
		args := []string{q.Cmd, q.Name}
		port := strconv.Itoa(q.Port)
		switch q.Cmd {
		case "start", "stop", "restart", "update", "backup":
		case "set":
			args = append(args, "-ram", q.RAM, "-port", port, "-offline="+strconv.FormatBool(q.Offline),
				"-gaming="+strconv.FormatBool(q.Gaming), "-idle-stop", strconv.Itoa(q.IdleStop))
			if q.CopyEvery != nil && q.CopyKeep != nil {
				args = append(args, "-copy-every", strconv.Itoa(*q.CopyEvery), "-copy-keep", strconv.Itoa(*q.CopyKeep))
			}
			if q.Geyser > 0 {
				args = append(args, "-geyser", strconv.Itoa(q.Geyser))
			}
		case "import-server":
			if q.Path == "" {
				http.Error(w, "falta la ruta", http.StatusBadRequest)
				return
			}
			args = append(args, q.Path, "-version", q.Version)
			if q.Eula {
				args = append(args, "-eula")
			}
		case "import", "restore":
			if q.Path == "" {
				http.Error(w, "falta la ruta", http.StatusBadRequest)
				return
			}
			args = append(args, q.Path)
		case "create":
			args = append(args, "-kind", q.Kind, "-ram", q.RAM, "-port", port, "-version", q.Version, "-offline="+strconv.FormatBool(q.Offline),
				"-seed", q.Seed, "-world", q.World, "-structures="+strconv.FormatBool(q.Structures), "-hardcore="+strconv.FormatBool(q.Hardcore))
			if q.Eula {
				args = append(args, "-eula")
			}
		default:
			http.Error(w, "comando inválido", http.StatusBadRequest)
			return
		}
		out, err := runSelf(args...)
		if err != nil {
			log.Printf("%s %s: %s", q.Cmd, q.Name, out)
		}
		reply(w, map[string]any{"ok": err == nil, "msg": out})
	}))
	mux.HandleFunc("/api/cmd", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name, Line string }
		if !readBody(w, r, &q) {
			return
		}
		d, _, ok := srv(w, q.Name)
		if !ok {
			return
		}
		if err := sendCmd(d, q.Line); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/players", guard(func(w http.ResponseWriter, r *http.Request) {
		d, _, ok := srv(w, r.URL.Query().Get("name"))
		if !ok {
			return
		}
		_, up := pidOf(d)
		reply(w, playerRows(d, up))
	}))
	mux.HandleFunc("/api/restore", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name, Player, File string }
		if !readBody(w, r, &q) {
			return
		}
		d, _, ok := srv(w, q.Name)
		if !ok {
			return
		}
		if err := restore(d, q.Player, q.File); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/mods/upload", guard(func(w http.ResponseWriter, r *http.Request) {
		d, c, ok := srv(w, r.URL.Query().Get("name"))
		if !ok {
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<30)
		mr, err := r.MultipartReader() // en streaming: no copia el jar a un temporal antes de guardarlo
		if err != nil {
			http.Error(w, "petición inválida", http.StatusBadRequest)
			return
		}
		if c.ModsDir() == "" {
			http.Error(w, errVanilla.Error(), http.StatusBadRequest)
			return
		}
		if _, err := snapMods(d, c, "añadir archivos"); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		n := 0
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if part.FormName() != "file" {
				continue
			}
			if err := addMod(d, c, part.FileName(), part); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			n++
		}
		reply(w, map[string]any{"ok": true, "n": n})
	}))
	mux.HandleFunc("/api/invites", guard(func(w http.ResponseWriter, r *http.Request) {
		invMu.Lock()
		defer invMu.Unlock()
		reply(w, loadInvites())
	}))
	mux.HandleFunc("/api/invites/new", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Server, Label string }
		if !readBody(w, r, &q) {
			return
		}
		inv, err := createInvite(q.Server, q.Label)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply(w, inv)
	}))
	mux.HandleFunc("/api/invites/del", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Code string }
		if !readBody(w, r, &q) {
			return
		}
		if err := deleteInvite(q.Code); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/quit", guard(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"ok": true})
		go func() { cancelJobs(); time.Sleep(300 * time.Millisecond); os.Exit(0) }() // los servidores de Minecraft siguen corriendo
	}))

	openBrowser()
	die(http.Serve(ln, mux))
}
