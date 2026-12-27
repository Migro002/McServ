package main

// Modpacks .mrpack (el formato de Modrinth): crear un servidor desde uno y exportar los mods de un servidor.
// https://support.modrinth.com/en/articles/8802351-modrinth-modpack-format-mrpack

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const packIndex = "modrinth.index.json"

type packFile struct {
	Path   string `json:"path"`
	Hashes struct {
		SHA1   string `json:"sha1"`
		SHA512 string `json:"sha512"`
	} `json:"hashes"`
	Env       map[string]string `json:"env,omitempty"` // client y server: required, optional o unsupported
	Downloads []string          `json:"downloads"`
	FileSize  int64             `json:"fileSize"`
}

type pack struct {
	FormatVersion int               `json:"formatVersion"`
	Game          string            `json:"game"`
	VersionID     string            `json:"versionId"`
	Name          string            `json:"name"`
	Files         []packFile        `json:"files"`
	Dependencies  map[string]string `json:"dependencies"`
}

// los únicos sitios de descarga que admite el formato
var packHosts = []string{"cdn.modrinth.com", "github.com", "raw.githubusercontent.com", "gitlab.com"}

var packLinkOK = func(u *url.URL) bool { return u.Scheme == "https" && slices.Contains(packHosts, u.Host) }

func readPack(src string) (p pack, err error) {
	z, err := zip.OpenReader(src)
	if err != nil {
		return p, fmt.Errorf("no pude abrir el modpack: %v", err)
	}
	defer z.Close()
	f, err := z.Open(packIndex)
	if err != nil {
		return p, errors.New("ese archivo no es un modpack .mrpack de Modrinth")
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, 32<<20)).Decode(&p); err != nil || p.FormatVersion != 1 || p.Game != "minecraft" || p.Dependencies["minecraft"] == "" {
		return p, errors.New("formato de modpack no reconocido")
	}
	for dep := range p.Dependencies {
		if dep != "minecraft" && packKind(dep) == "" {
			return p, fmt.Errorf("este modpack usa %q, que mcserv no conoce", dep)
		}
	}
	p.Files = slices.DeleteFunc(p.Files, func(f packFile) bool { return f.Env["server"] == "unsupported" })
	for _, f := range p.Files {
		if strings.ContainsAny(f.Path, `\:`) || !filepath.IsLocal(filepath.FromSlash(f.Path)) || len(f.Hashes.SHA512) != 128 {
			return p, fmt.Errorf("el modpack trae un archivo no válido: %q", f.Path)
		}
	}
	return p, nil
}

// packKind es el tipo de servidor de una dependencia del modpack ("" si no la conoce).
func packKind(dep string) string {
	for k, i := range kinds {
		if i.dep != "" && i.dep == dep {
			return k
		}
	}
	return ""
}

// fetchPackFile prueba cada enlace dos veces: en un modpack de cientos de archivos algún corte es normal.
func fetchPackFile(ctx context.Context, f packFile, dest string, progress func(done, total int64)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	err := fmt.Errorf("%s no tiene ningún enlace de descarga permitido", f.Path)
	for _, link := range append(slices.Clone(f.Downloads), f.Downloads...) {
		if u, e := url.Parse(link); e != nil || !packLinkOK(u) {
			continue
		}
		if err = downloadVerified(ctx, link, dest, f.Hashes.SHA512, f.FileSize, progress); err == nil {
			return os.Chmod(dest, 0o644)
		}
		if ctx.Err() != nil {
			return err
		}
		err = fmt.Errorf("%s: %w", f.Path, err)
	}
	return err
}

// createFromPack crea el servidor d a partir de un .mrpack. c trae RAM, puerto y modo no premium.
func createFromPack(ctx context.Context, d string, c Config, src string, progress func(done, total int64)) ([]string, error) {
	src = expandHome(src)
	p, err := readPack(src)
	if err != nil {
		return nil, err
	}
	for dep, v := range p.Dependencies {
		if dep != "minecraft" {
			c.Kind, c.Loader = packKind(dep), v
		}
	}
	if err := checkCfg(c); err != nil {
		return nil, err
	}
	var done, total int64
	for _, f := range p.Files {
		total += f.FileSize
	}
	err = stageServer(d, func(stage string) error {
		tmp := filepath.Join(stage, modStage)
		srv := filepath.Join(tmp, "srv")
		if err := os.MkdirAll(srv, 0o755); err != nil {
			return err
		}
		// primero el servidor, para fallar pronto; se coloca al final para que el modpack no lo pise
		if err := install(ctx, srv, &c, p.Dependencies["minecraft"]); err != nil {
			return err
		}
		for _, f := range p.Files { // shortcut: de uno en uno; en paralelo si los modpacks grandes tardan demasiado
			if err := fetchPackFile(ctx, f, filepath.Join(stage, filepath.FromSlash(f.Path)), func(n, _ int64) { progress(done+n, total) }); err != nil {
				return err
			}
			done += f.FileSize
		}
		if err := unzip(src, filepath.Join(tmp, "x")); err != nil {
			return err
		}
		for _, o := range []string{"overrides", "server-overrides"} { // el segundo manda
			from := filepath.Join(tmp, "x", o)
			if _, err := os.Stat(from); err != nil {
				continue
			}
			if err := copyTree(from, stage); err != nil {
				return err
			}
		}
		for _, f := range []string{"console.in", "console.port", "mcserv.pid"} {
			os.Remove(filepath.Join(stage, f))
		}
		if err := fixModNames(filepath.Join(stage, "mods")); err != nil {
			return err
		}
		ents, err := os.ReadDir(srv)
		if err != nil {
			return err
		}
		for _, e := range ents {
			to := filepath.Join(stage, e.Name())
			if err := os.RemoveAll(to); err != nil {
				return err
			}
			if err := os.Rename(filepath.Join(srv, e.Name()), to); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(tmp); err != nil {
			return err
		}
		return trySaveCfg(stage, c)
	})
	if err != nil {
		return nil, err
	}
	return []string{fmt.Sprintf("Creado desde %s %s, con %d archivos", p.Name, p.VersionID, len(p.Files))}, nil
}

// fixModNames: el resto de mcserv solo ve los .jar con nombres que admite.
func fixModNames(dir string) error {
	ents, _ := os.ReadDir(dir)
	for i, e := range ents {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(n, ".jar") || validJar(n) {
			continue
		}
		to := badNameRe.ReplaceAllString(n, "_")
		if _, err := os.Lstat(filepath.Join(dir, to)); err == nil || !validJar(to) {
			to = "mod-" + strconv.Itoa(i) + ".jar"
		}
		if err := os.Rename(filepath.Join(dir, n), filepath.Join(dir, to)); err != nil {
			return err
		}
	}
	return nil
}

// loaderVersion es la versión guardada o, en Fabric, la que lleva dentro el lanzador.
func loaderVersion(d string, c Config) (string, error) {
	if c.Loader != "" {
		return c.Loader, nil
	}
	z, err := zip.OpenReader(filepath.Join(d, "server.jar"))
	if err != nil {
		return "", err
	}
	defer z.Close()
	f, err := z.Open("install.properties")
	if err != nil {
		return "", errors.New("no sé qué versión del cargador de mods usa este servidor")
	}
	defer f.Close()
	for s := bufio.NewScanner(io.LimitReader(f, 1<<16)); s.Scan(); {
		if v, ok := strings.CutPrefix(s.Text(), "fabric-loader-version="); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", errors.New("no sé qué versión del cargador de mods usa este servidor")
}

// exportPack crea un .mrpack con los mods activos: los de Modrinth como enlaces y el resto dentro del archivo.
func exportPack(ctx context.Context, d string, c Config, dest string, withConfig bool, progress func(done, total int64)) (warn []string, err error) {
	if kinds[c.Kind].dep == "" {
		return nil, errors.New("solo se pueden exportar como modpack los servidores con mods")
	}
	if dest, err = checkDest(d, dest, ".mrpack"); err != nil {
		return nil, err
	}
	loader, err := loaderVersion(d, c)
	if err != nil {
		return nil, err
	}
	have, err := identify(ctx, d, c)
	if err != nil {
		return nil, err
	}
	have = slices.DeleteFunc(have, func(m installedMod) bool { return !m.on() })
	var ids []string
	for _, m := range have {
		if m.v.ID != "" {
			ids = append(ids, m.v.ProjectID)
		}
	}
	sides := map[string]map[string]string{}
	if len(ids) > 0 {
		var ps []struct {
			ID     string
			Client string `json:"client_side"`
			Server string `json:"server_side"`
		}
		if err := modrinth(ctx, "/projects", url.Values{"ids": {quoted(ids...)}}, nil, &ps); err != nil {
			return nil, err
		}
		side := func(s string) string {
			if s == "unsupported" {
				return s
			}
			// también los «optional», como Fabric API: si el jugador no los instala, otros mods fallan
			return "required"
		}
		for _, p := range ps {
			sides[p.ID] = map[string]string{"client": side(p.Client), "server": side(p.Server)}
		}
	}
	p := pack{FormatVersion: 1, Game: "minecraft", VersionID: time.Now().Format("2006.1.2"), Name: filepath.Base(d), Files: []packFile{},
		Dependencies: map[string]string{"minecraft": mcVersion(d, c), kinds[c.Kind].dep: loader}}
	var inside []string
	for _, m := range have {
		i := slices.IndexFunc(m.v.Files, func(f mrFile) bool { return f.Hashes.SHA512 == m.hash })
		if i < 0 {
			inside = append(inside, m.file)
			continue
		}
		f := packFile{Path: "mods/" + m.file, Env: sides[m.v.ProjectID], Downloads: []string{m.v.Files[i].URL}, FileSize: m.v.Files[i].Size}
		f.Hashes.SHA1, f.Hashes.SHA512 = m.v.Files[i].Hashes.SHA1, m.hash
		p.Files = append(p.Files, f)
	}
	if len(inside) > 0 {
		warn = append(warn, "Van dentro del archivo porque Modrinth no los reconoce: "+strings.Join(inside, ", ")+". Comprueba que su autor permite compartirlos")
	}
	err = zipTo(dest, func(z *zip.Writer) error {
		w, err := z.Create(packIndex)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			return err
		}
		add := func(rel string, clean bool) error {
			b, err := os.ReadFile(filepath.Join(d, filepath.FromSlash(rel)))
			if err != nil {
				return err
			}
			if clean && textRe.MatchString(rel) {
				b = redact(rel, b)
			}
			w, err := z.Create("overrides/" + rel)
			if err != nil {
				return err
			}
			_, err = w.Write(b)
			return errors.Join(err, ctx.Err())
		}
		for i, n := range inside {
			if err := add("mods/"+n, false); err != nil {
				return err
			}
			progress(int64(i+1), int64(len(inside)))
		}
		if _, err := os.Stat(filepath.Join(d, "config")); !withConfig || err != nil {
			return nil
		}
		return filepath.WalkDir(filepath.Join(d, "config"), func(path string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(d, path)
			if rel = filepath.ToSlash(rel); !wanted(rel, exportOpts{Config: true}, nil) {
				return nil
			}
			return add(rel, true)
		})
	})
	return warn, err
}

func packRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	type req struct {
		Name, Path, RAM            string
		Port                       int
		Offline, Eula, WithConfigs bool
	}
	post := func(path string, f func(q req) error) {
		mux.HandleFunc(path, guard(func(w http.ResponseWriter, r *http.Request) {
			var q req
			if !readBody(w, r, &q) {
				return
			}
			if !validName(q.Name) {
				http.Error(w, "nombre inválido", http.StatusBadRequest)
				return
			}
			if err := f(q); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			reply(w, map[string]any{"ok": true})
		}))
	}
	post("/api/pack/create", func(q req) error {
		c := Config{RAM: q.RAM, Port: q.Port, Offline: q.Offline, CopyEvery: copyEveryNew, CopyKeep: copyKeepNew}
		if err := checkCfg(c); err != nil {
			return err
		}
		if !q.Eula {
			return errors.New("debes aceptar el EULA de Mojang")
		}
		if anyRunning("pack/") {
			return errBusy
		}
		startJob("pack/"+q.Name, "", func(ctx context.Context, p func(int64, int64)) ([]string, error) {
			return createFromPack(ctx, filepath.Join(root(), q.Name), c, q.Path, p)
		})
		return nil
	})
	post("/api/pack/cancel", func(q req) error { cancelJob("pack/" + q.Name); return nil })
	mux.HandleFunc("/api/pack/status", guard(func(w http.ResponseWriter, r *http.Request) {
		jobMu.Lock()
		defer jobMu.Unlock()
		reply(w, jobs["pack/"+r.URL.Query().Get("name")])
	}))
	// comparte tarea con la exportación normal: mismo progreso, y nunca las dos a la vez
	post("/api/pack/export", func(q req) error {
		d := filepath.Join(root(), q.Name)
		c, err := tryCfg(d)
		if err != nil {
			return err
		}
		if !startJob("export/"+q.Name, expandHome(q.Path), func(ctx context.Context, p func(int64, int64)) ([]string, error) {
			return exportPack(ctx, d, c, q.Path, q.WithConfigs, p)
		}) {
			return errBusy
		}
		return nil
	})
}
