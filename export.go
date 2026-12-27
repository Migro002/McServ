package main

// Exportar un servidor a .zip y volver a crearlo desde ese .zip.

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const manifestName = "mcserv-export.json"

type exportOpts struct {
	Worlds, Config, Addons, Backups, Logs, Other bool
	Server                                       bool // server.jar, libraries y versions ("servidor completo")
	Secrets                                      bool // contraseñas, tokens y claves
}

type exportInfo struct {
	Format  int       `json:"format"`
	Name    string    `json:"name"`
	Version string    `json:"version,omitempty"`
	Level   string    `json:"level"`
	Created time.Time `json:"created"`
	Secrets bool      `json:"secrets"`
}

var (
	keyFileRe = regexp.MustCompile(`(?i)(^|/)\.env$|\.(pem|key|p12|jks|keystore)$|(auth|login)[^/]*/.*\.(db|sqlite|ldb)$|(^|/)(authme|auths)\.(db|sqlite)$|(^|/)easyauth/`)
	textRe    = regexp.MustCompile(`(?i)\.(properties|ya?ml|toml|conf|cfg|ini|json5?|txt)$`)
	// shortcut: solo claves con nombre reconocible y una por línea; un plugin puede guardar secretos de otra forma.
	secretRe = regexp.MustCompile(`(?im)^([ \t-]*["']?[\w.-]*(?:password|passwd|secret|token|api[-_]?key|webhook)[\w.-]*["']?[ \t]*[:=])([^\r\n]*)`)
	inlineRe = regexp.MustCompile(`(?i)("[\w.-]*(?:password|passwd|secret|token|api[-_]?key|webhook)[\w.-]*"\s*:\s*)"(?:[^"\\\r\n]|\\.)*"`) // JSON escrito en una sola línea
	passRe   = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[-_]?key|webhook)["']?[ \t]*[:=]$`)
	numRe    = regexp.MustCompile(`^-?\d+,?$`)
	plainRe  = regexp.MustCompile(`^(true|false|null|-?\d+)?,?$|^[\[{]`)
)

func redact(path string, b []byte) []byte {
	b = inlineRe.ReplaceAll(b, []byte(`$1""`))
	return secretRe.ReplaceAllFunc(b, func(m []byte) []byte {
		g := secretRe.FindSubmatch(m)
		val := strings.TrimSpace(string(g[2]))
		// un número suelto suele ser un ajuste (max-tokens), salvo que la clave sea la propia contraseña o clave
		if plainRe.MatchString(val) && !(numRe.MatchString(val) && passRe.Match(g[1])) {
			return m
		}
		out := string(g[1])
		ext := strings.ToLower(filepath.Ext(path))
		if val[0] == '"' || val[0] == '\'' || strings.HasPrefix(ext, ".json") {
			out += ` ""`
			if strings.HasSuffix(val, ",") {
				out += ","
			}
		}
		return []byte(out)
	})
}

// wanted decide si rel (ruta con "/") entra en la exportación.
func wanted(rel string, o exportOpts, worlds map[string]bool) bool {
	top, _, nested := strings.Cut(rel, "/")
	base := rel[strings.LastIndexByte(rel, '/')+1:]
	low := "/" + strings.ToLower(rel) + "/"
	switch {
	case rel == "mcserv.json":
		return true
	// temporales, cachés y archivos de un proceso en marcha: nunca
	case base == "console.in" || base == "mcserv.pid" || base == ".mcserv.lock" || base == "session.lock" ||
		base == ".console_history" || base == "mcserv.javapath" || base == manifestName,
		strings.HasSuffix(base, ".tmp"), strings.HasSuffix(base, ".part"), strings.HasSuffix(base, ".lock"),
		strings.Contains(low, "/cache/"), strings.Contains(low, "/.cache/"), strings.Contains(low, "/.paper-remapped/"),
		top == ".fabric", top == ".import-tmp", top == modStage, top == ".mixin.out":
		return false
	case top == copiesDir && !worlds[top]: // multiplicarían el tamaño del .zip
		return false
	case !o.Secrets && keyFileRe.MatchString(rel):
		return false
	case top == "server.jar" || top == "bedrock_server" || top == "bedrock_server.exe" || top == "definitions" || top == "profanity_filter.wlist" || top == "libraries" || top == "versions" || !nested && strings.HasSuffix(top, ".jar"):
		return o.Server
	case top == "respaldos" || top == modSnaps || top == "players.json" || strings.Contains(top, ".bak-"):
		return o.Backups
	case top == "plugins" || top == "mods" || top == "behavior_packs" || top == "resource_packs":
		return o.Addons
	case top == "logs" || top == "crash-reports" || strings.HasSuffix(base, ".log") || rel == "latest.out" || rel == "previous.out":
		return o.Logs
	case worlds[top]:
		return o.Worlds
	case top == "config" || top == "defaultconfigs" || !nested && (textRe.MatchString(top) || top == "server-icon.png"):
		return o.Config
	}
	return o.Other
}

func worldDirs(d string) map[string]bool {
	l := levelName(d)
	m := map[string]bool{"worlds": true, l: true, l + "_nether": true, l + "_the_end": true}
	ents, _ := os.ReadDir(d)
	for _, e := range ents {
		if _, err := os.Stat(filepath.Join(d, e.Name(), "level.dat")); err == nil {
			m[e.Name()] = true
		}
	}
	return m
}

// mcVersion es la versión guardada o, en servidores creados antes, la que trae el jar o el log.
func mcVersion(d string, c Config) string {
	if c.Version != "" {
		return c.Version
	}
	if z, err := zip.OpenReader(filepath.Join(d, "server.jar")); err == nil {
		defer z.Close()
		if f, err := z.Open("version.json"); err == nil {
			defer f.Close()
			var v struct{ ID string }
			if json.NewDecoder(f).Decode(&v) == nil && v.ID != "" {
				return v.ID
			}
		}
	}
	if f, err := os.Open(filepath.Join(d, "latest.out")); err == nil {
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, 64<<10))
		if m := regexp.MustCompile(`Starting minecraft server version (\S+)`).FindSubmatch(b); m != nil {
			return string(m[1])
		}
	}
	return ""
}

type ctxReader struct {
	ctx  context.Context
	r    io.Reader
	read func(int64)
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	c.read(int64(n))
	return n, err
}

// checkDest valida dónde se va a guardar una exportación de d.
func checkDest(d, dest, ext string) (string, error) {
	dest = expandHome(dest)
	if !filepath.IsAbs(dest) || !strings.HasSuffix(strings.ToLower(dest), ext) {
		return "", fmt.Errorf("el destino debe ser una ruta completa terminada en %s", ext)
	}
	if rel, e := filepath.Rel(d, dest); e == nil && !strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("elige un destino fuera de la carpeta del servidor")
	}
	if _, e := os.Lstat(dest); e == nil {
		return "", fmt.Errorf("%s ya existe: elige otro nombre", dest)
	}
	return dest, nil
}

// zipTo escribe un zip en un temporal y lo pone en dest solo si fill termina bien.
func zipTo(dest string, fill func(*zip.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".*.part") // nace con permisos 0600
	if err != nil {
		return err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }() // tras el rename no hay nada que borrar
	z := zip.NewWriter(tmp)
	if err := fill(z); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil { // Windows no deja renombrar un archivo abierto
		return err
	}
	if _, e := os.Lstat(dest); e == nil {
		return fmt.Errorf("%s ya existe: elige otro nombre", dest)
	}
	return os.Rename(tmp.Name(), dest)
}

// exportServer crea dest. progress recibe (bytes leídos, total). Devuelve avisos.
// Si falla o se cancela no queda ningún archivo.
func exportServer(ctx context.Context, d, dest string, o exportOpts, progress func(done, total int64)) (warn []string, err error) {
	c, err := tryCfg(d)
	if err != nil {
		return nil, err
	}
	if dest, err = checkDest(d, dest, ".zip"); err != nil {
		return nil, err
	}
	unlock, err := lock(d)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, up := pidOf(d); up {
		return nil, fmt.Errorf("apaga el servidor antes de exportar (copiar un mundo en uso lo puede corromper)")
	}

	type file struct {
		path, rel string
		size      int64
	}
	var files []file
	var total int64
	worlds := worldDirs(d)
	err = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == d {
			return err
		}
		rel, _ := filepath.Rel(d, p)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			return nil
		}
		if !wanted(rel, o, worlds) {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			if info.Mode()&fs.ModeSymlink != 0 {
				warn = append(warn, "enlace simbólico NO incluido: "+rel)
			}
			return nil
		}
		files = append(files, file{p, rel, info.Size()})
		total += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}

	return warn, zipTo(dest, func(z *zip.Writer) error {
		m, err := z.Create(manifestName)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(m).Encode(exportInfo{1, filepath.Base(d), mcVersion(d, c), levelName(d), time.Now(), o.Secrets}); err != nil {
			return err
		}
		var done int64
		buf := make([]byte, 128<<10)
		count := func(n int64) { done += n; progress(done, total) }
		for _, f := range files {
			h := &zip.FileHeader{Name: f.rel, Method: zip.Deflate, Modified: time.Now()}
			if f.rel == "mcserv.json" { // la ruta del Java elegido es de este equipo y puede llevar el nombre de usuario
				shared := c
				shared.JavaPath = ""
				w, err := z.CreateHeader(h)
				if err != nil {
					return err
				}
				if err := json.NewEncoder(w).Encode(shared); err != nil {
					return err
				}
				count(f.size)
				continue
			}
			h.Method = zipMethod(f.rel)
			w, err := z.CreateHeader(h)
			if err != nil {
				return err
			}
			in, err := os.Open(f.path)
			if err != nil {
				return err
			}
			var r io.Reader = ctxReader{ctx, in, count}
			if !o.Secrets && textRe.MatchString(f.rel) && f.size < 2<<20 && !worlds[strings.Split(f.rel, "/")[0]] {
				var b []byte
				if b, err = io.ReadAll(r); err == nil {
					_, err = w.Write(redact(f.rel, b))
				}
			} else {
				_, err = io.CopyBuffer(w, r, buf)
			}
			in.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func zipMethod(rel string) uint16 {
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".mca", ".mcc", ".jar", ".zip", ".gz", ".dat", ".png": // ya vienen comprimidos: recomprimir gasta CPU
		return zip.Store
	}
	return zip.Deflate
}

func readExportInfo(src string) (i exportInfo, err error) {
	z, err := zip.OpenReader(src)
	if err != nil {
		return i, fmt.Errorf("no es un .zip válido: %v", err)
	}
	defer z.Close()
	f, err := z.Open(manifestName)
	if err != nil {
		return i, fmt.Errorf("ese .zip no es una exportación de mcserv (para un mundo suelto usa «Importar mundo»)")
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, 1<<16)).Decode(&i); err != nil || i.Format != 1 {
		return i, fmt.Errorf("formato de exportación no reconocido")
	}
	return i, nil
}

// importServer crea el servidor name desde una exportación. Todo se prepara aparte y
// aparece de golpe al final: un fallo no deja un servidor a medias.
func importServer(name, src, version string) (notes []string, err error) {
	if !validName(name) {
		return nil, fmt.Errorf("nombre inválido")
	}
	src = expandHome(src)
	info, err := readExportInfo(src)
	if err != nil {
		return nil, err
	}
	d := filepath.Join(root(), name)
	if _, e := os.Lstat(d); e == nil {
		return nil, fmt.Errorf("ya existe un servidor llamado %s", name)
	}
	if err := os.MkdirAll(root(), 0o755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(root(), ".import-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err := unzip(src, stage); err != nil {
		return nil, err
	}
	for _, f := range []string{"console.in", "mcserv.pid", manifestName} {
		os.Remove(filepath.Join(stage, f))
	}
	c, err := tryCfg(stage)
	if err != nil {
		return nil, err
	}
	if err := checkCfg(c); err != nil {
		return nil, err
	}
	used := usedPorts()
	for c.Geyser > 0 && c.Geyser < 65535 && used[c.Geyser] {
		c.Geyser++
	}
	used[c.Geyser] = true
	if old := c.Port; used[old] {
		for c.Port < 65535 && used[c.Port] {
			c.Port++
		}
		notes = append(notes, fmt.Sprintf("el puerto %d ya lo usa otro servidor: se asignó el %d", old, c.Port))
	}
	if version == "" {
		version = info.Version
	}
	c.JavaPath = "" // la ruta de otro equipo no vale aquí, y un zip no decide qué se ejecuta
	if _, e := runArgs(stage, c); e != nil {
		if version == "" {
			return nil, fmt.Errorf("la exportación no trae el servidor ni su versión: elige una versión de Minecraft")
		}
		if version != info.Version {
			c.Loader = "" // era para la otra versión
		}
		if err := install(context.Background(), stage, &c, version); err != nil {
			return nil, err
		}
	}
	saveCfg(stage, c)
	if l := info.Level; l != "" && !strings.ContainsAny(l, "/\\\r\n") && l != ".." {
		pp := filepath.Join(stage, "server.properties")
		props, _ := os.ReadFile(pp)
		if err := writeAtomic(pp, []byte(setProp(string(props), "level-name", l)), 0o644); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "eula.txt"), []byte("eula=true\n"), 0o644); err != nil {
		return nil, err
	}
	if !info.Secrets {
		notes = append(notes, "la exportación no incluía contraseñas ni tokens: vuelve a ponerlos si los usabas")
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return nil, err
	}
	return notes, os.Rename(stage, d)
}
