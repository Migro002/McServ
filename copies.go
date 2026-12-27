package main

// Copias del mundo: periódicas con mcserv abierto, o a mano. Cada una es un .zip en <servidor>/copias.

import (
	"archive/zip"
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	copiesDir = "copias"
	// lo que se pone a los servidores nuevos; los que ya existían siguen sin copias hasta que se activen
	copyEveryNew = 6 // horas
	copyKeepNew  = 5
	diskReserve  = 1 << 30 // una copia nunca deja al servidor sin sitio para guardar
)

var (
	copyRe      = regexp.MustCompile(`^\d{8}-\d{6}\.zip$`)
	saveTimeout = 5 * time.Minute // un mundo grande en un disco lento tarda en guardarse
)

type worldCopy struct {
	File string    `json:"file"`
	At   time.Time `json:"at"`
	Size int64     `json:"size"`
	done time.Time // cuándo se terminó de escribir
}

// listCopies da las copias del mundo, de la más nueva a la más vieja.
func listCopies(d string) []worldCopy {
	out := []worldCopy{}
	ents, _ := os.ReadDir(filepath.Join(d, copiesDir)) // ya viene ordenado
	for i := len(ents) - 1; i >= 0; i-- {
		n := ents[i].Name()
		at, ok := stamp(n)
		if info, err := ents[i].Info(); ok && err == nil && copyRe.MatchString(n) {
			out = append(out, worldCopy{n, at, info.Size(), info.ModTime()})
		}
	}
	return out
}

type worldFile struct {
	path, rel string // rel: dentro del zip, con "/"
	size      int64
	mod       time.Time
}

// worldFiles reúne el mundo y, si van aparte, su Nether y su End.
// shortcut: no incluye mundos añadidos por plugins (Multiverse); si hacen falta, recorrer worldDirs.
func worldFiles(d string, c Config) (files []worldFile, err error) {
	w := worldPath(d, c)
	for _, dim := range dims {
		real, err := filepath.EvalSymlinks(w + dim) // WalkDir no entra en un mundo enlazado desde otro disco
		if err != nil {
			if dim != "" && os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("todavía no hay mundo que copiar: %w", err)
		}
		err = filepath.WalkDir(real, func(p string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() || e.Name() == "session.lock" { // Windows no deja leer session.lock en uso
				return gone(err)
			}
			info, err := e.Info()
			if err != nil {
				return gone(err)
			}
			rel, _ := filepath.Rel(real, p)
			files = append(files, worldFile{p, filepath.Base(w) + dim + "/" + filepath.ToSlash(rel), info.Size(), info.ModTime()})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// gone perdona los temporales que el servidor borra mientras se recorre el mundo.
func gone(err error) error {
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// consoleTail lee las líneas que el servidor escribe a partir de ahora.
type consoleTail struct {
	d    string
	f    *os.File
	r    *bufio.Reader
	part string
}

func tailConsole(d string) (*consoleTail, error) {
	f, err := os.Open(filepath.Join(d, "latest.out"))
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		return nil, err
	}
	return &consoleTail{d: d, f: f, r: bufio.NewReader(f)}, nil
}

func (t *consoleTail) line(limit time.Time) (string, error) {
	for {
		s, err := t.r.ReadString('\n')
		t.part += s
		if err == nil {
			s, t.part = strings.TrimSpace(t.part), ""
			return s, nil
		}
		if err != io.EOF {
			return "", err
		}
		if _, up := pidOf(t.d); !up {
			return "", errors.New("el servidor se apagó durante la copia")
		}
		if time.Now().After(limit) {
			return "", errors.New("el servidor no confirmó que había guardado el mundo: mira la consola")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// holdWorld hace que el servidor encendido guarde todo y deje de tocar los archivos hasta releaseWorld.
// En Bedrock devuelve además qué copiar y cuántos bytes de cada archivo: lo que haya de más es posterior.
// Bedrock escribe sus cambios cada pocos segundos: su copia es coherente, pero puede no llevar los últimos.
func holdWorld(d string, c Config) (sizes map[string]int64, err error) {
	t, err := tailConsole(d)
	if err != nil {
		return nil, err
	}
	defer t.f.Close()
	limit := time.Now().Add(saveTimeout)
	if c.Kind != bedrock {
		if err := errors.Join(sendCmd(d, "save-off"), sendCmd(d, "save-all flush")); err != nil {
			return nil, err
		}
		for {
			l, err := t.line(limit)
			if err != nil {
				return nil, err
			}
			switch msg := infoMsg(l); {
			case strings.HasPrefix(msg, "Saved the "): // "game", o "world" hasta 1.12
				return nil, nil
			case strings.HasPrefix(msg, "Unable to save the game"), strings.HasPrefix(msg, "Saving failed"):
				return nil, errors.New("Minecraft no pudo guardar el mundo: " + msg)
			}
		}
	}
	if err := errors.Join(sendCmd(d, "save hold"), sendCmd(d, "save query")); err != nil {
		return nil, err
	}
	for {
		l, err := t.line(limit)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(l, "A previous save has not been completed.") { // aún está guardando
			time.Sleep(time.Second)
			if err := sendCmd(d, "save query"); err != nil {
				return nil, err
			}
		}
		if strings.HasPrefix(infoMsg(l), "Data saved.") {
			if l, err = t.line(limit); err != nil {
				return nil, err
			}
			return bedrockSaved(l, levelName(d))
		}
	}
}

func releaseWorld(d string, c Config) error {
	if c.Kind == bedrock {
		return sendCmd(d, "save resume")
	}
	return sendCmd(d, "save-on")
}

// bedrockSaved interpreta "world/db/CURRENT:16, world/level.dat:3049". Se corta por el nombre del mundo
// porque puede llevar comas.
func bedrockSaved(line, level string) (map[string]int64, error) {
	bad := fmt.Errorf("no entiendo la lista de archivos que dio Bedrock: %.200q", line)
	rest, ok := strings.CutPrefix(line, level+"/")
	if !ok {
		return nil, bad
	}
	m := map[string]int64{}
	for _, s := range strings.Split(rest, ", "+level+"/") {
		i := strings.LastIndexByte(s, ':')
		if i < 0 {
			return nil, bad
		}
		n, err := strconv.ParseInt(s[i+1:], 10, 64)
		if err != nil || n < 0 || !filepath.IsLocal(s[:i]) {
			return nil, bad
		}
		m[s[:i]] = n
	}
	return m, nil
}

// copyWorld hace una copia del mundo, también con el servidor encendido, y borra las que sobran.
func copyWorld(d string) (file string, err error) {
	c, err := tryCfg(d)
	if err != nil {
		return "", err
	}
	up, unlock, err := quiet(d) // reservado: nadie lo enciende ni lo apaga a media copia
	if err != nil {
		return "", err
	}
	defer unlock()
	files, err := worldFiles(d, c)
	if err != nil {
		return "", err
	}
	need := int64(diskReserve)
	for _, f := range files {
		need += f.size
	}
	dir := filepath.Join(d, copiesDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if free, ok := freeSpace(dir); ok && free < need {
		return "", fmt.Errorf("no hay sitio para otra copia: hacen falta %d MB libres y quedan %d MB", need>>20, free>>20)
	}
	file = time.Now().Format(stampFmt) + ".zip"
	err = zipTo(filepath.Join(dir, file), func(z *zip.Writer) (err error) {
		var sizes map[string]int64
		if up { // el .part ya existe: si mcserv muere aquí, healCopy sabrá que hay que reanudar el guardado
			defer func() {
				if _, still := pidOf(d); still {
					err = errors.Join(err, releaseWorld(d, c))
				}
			}()
			if sizes, err = holdWorld(d, c); err != nil {
				return err
			}
			if files, err = worldFiles(d, c); err != nil { // al guardar pueden haber aparecido archivos
				return err
			}
		}
		return zipWorld(z, files, sizes, filepath.Base(worldPath(d, c)))
	})
	if err != nil {
		return "", err
	}
	keep := c.CopyKeep
	if keep == 0 {
		keep = copyKeepNew
	}
	for i, old := range listCopies(d) {
		if i >= keep {
			if err := os.Remove(filepath.Join(dir, old.File)); err != nil {
				return "", fmt.Errorf("copia hecha, pero no pude borrar una antigua: %w", err)
			}
		}
	}
	return file, nil
}

// zipWorld guarda files. Con sizes (Bedrock encendido) solo esos, cortados a su tamaño, y tienen que estar todos.
func zipWorld(z *zip.Writer, files []worldFile, sizes map[string]int64, world string) error {
	n, level := 0, false
	for _, f := range files {
		rel := strings.TrimPrefix(f.rel, world+"/")
		size, listed := sizes[rel]
		if sizes != nil && !listed {
			continue
		}
		in, err := os.Open(f.path)
		if os.IsNotExist(err) { // Minecraft cambia el archivo de un jugador por otro nuevo cuando sale
			time.Sleep(200 * time.Millisecond)
			in, err = os.Open(f.path)
		}
		if os.IsNotExist(err) && sizes == nil && f.rel != world+"/level.dat" {
			continue // era un temporal
		}
		if err != nil {
			return err
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.rel, Method: zipMethod(f.rel), Modified: f.mod})
		if err == nil && listed {
			_, err = io.CopyN(w, in, size)
		} else if err == nil {
			_, err = io.Copy(w, in)
		}
		in.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", f.rel, err)
		}
		n++
		level = level || f.rel == world+"/level.dat"
	}
	if sizes != nil && n != len(sizes) {
		return errors.New("faltan archivos del mundo que Bedrock dice haber guardado")
	}
	if !level {
		return errors.New("el mundo no tiene level.dat: enciende el servidor una vez")
	}
	return nil
}

// restoreWorld pone la copia file como mundo del servidor, que debe estar apagado. El actual queda en <mundo>.bak-<fecha>.
func restoreWorld(d, file string) error {
	if !copyRe.MatchString(file) {
		return errors.New("copia inválida")
	}
	return replaceWorld(d, filepath.Join(d, copiesDir, file), levelName(d))
}

// healCopy arregla lo que deja una copia cortada (se cerró mcserv): el servidor seguiría sin guardar el mundo.
func healCopy(d string, c Config) {
	dir := filepath.Join(d, copiesDir)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		unlock, err := lock(d)
		if err != nil {
			return // la copia sigue en marcha
		}
		if _, up := pidOf(d); up {
			err = releaseWorld(d, c)
		}
		if err == nil {
			os.Remove(filepath.Join(dir, e.Name()))
		}
		unlock()
	}
}

// copyDue dice si toca copiar: pasó el plazo y el mundo cambió desde la última copia. Sin lo segundo, un
// servidor apagado iría cambiando las copias buenas por otras iguales.
func copyDue(d string, c Config, now time.Time) bool {
	if c.CopyEvery == 0 || !worldExists(d, c) {
		return false
	}
	if state, _, _ := status(d); state == stStarting || state == stStopping {
		return false
	}
	old := listCopies(d)
	if len(old) == 0 {
		return true
	}
	if now.Sub(old[0].done) < time.Duration(c.CopyEvery)*time.Hour {
		return false
	}
	files, err := worldFiles(d, c)
	for _, f := range files {
		if f.mod.After(old[0].done) {
			return true
		}
	}
	return err != nil // que el fallo salga en la interfaz
}

// copyErrs guarda por qué falló la última copia automática de cada servidor.
var (
	copyMu   sync.Mutex
	copyErrs = map[string]string{}
)

// copyWatch hace las copias periódicas. Solo corre con mcserv abierto. Cada copia va en un proceso aparte,
// así cerrar la interfaz no la corta.
func copyWatch() {
	retry := map[string]time.Time{}
	for ; ; time.Sleep(time.Minute) {
		for _, name := range serverNames() {
			d := filepath.Join(root(), name)
			c, err := tryCfg(d)
			if err != nil {
				continue
			}
			healCopy(d, c)
			out := "" // si ya no toca (se copió a mano o se desactivó), el fallo anterior deja de importar
			if copyDue(d, c, time.Now()) {
				if time.Now().Before(retry[name]) {
					continue
				}
				if out, err = runSelf("backup", name); err != nil {
					log.Printf("backup %s: %s", name, out)
					retry[name] = time.Now().Add(15 * time.Minute)
				} else {
					out = ""
				}
			}
			copyMu.Lock()
			copyErrs[name] = out
			copyMu.Unlock()
		}
	}
}

func copyRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	mux.HandleFunc("/api/copies", guard(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		d, _, ok := srv(w, name)
		if !ok {
			return
		}
		copyMu.Lock()
		defer copyMu.Unlock()
		reply(w, map[string]any{"copies": listCopies(d), "error": copyErrs[name]})
	}))
}
