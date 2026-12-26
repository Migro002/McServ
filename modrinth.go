package main

// Mod Center: buscar en Modrinth, instalar con dependencias, activar, actualizar y volver atrás.
// No hay base de datos propia: Modrinth reconoce cada .jar por su SHA-512, también los puestos a mano.

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	modrinthAPI = "https://api.modrinth.com/v2"
	modLinkOK   = func(u *url.URL) bool { return u.Scheme == "https" && u.Host == "cdn.modrinth.com" }
	hashed      sync.Map // ruta+tamaño+fecha -> SHA-512, para no releer cada jar en cada consulta
	badNameRe   = regexp.MustCompile(`[^A-Za-z0-9._+\-() \[\]]`)
	projectRe   = regexp.MustCompile(`^[A-Za-z0-9]{1,20}$`)
	modSnapRe   = regexp.MustCompile(`^\d{8}-\d{6}\.\d{3}$`)
)

const (
	modOff    = ".disabled" // Fabric y Paper solo cargan lo que termina en .jar
	modSnaps  = "respaldos-mods"
	modStage  = ".mods-tmp"
	snapNote  = "motivo.txt"
	keepSnaps = 20
)

type mrFile struct {
	Hashes   struct{ SHA1, SHA512 string }
	URL      string
	Filename string
	Primary  bool
	Size     int64
}

type mrVersion struct {
	ID            string
	ProjectID     string `json:"project_id"`
	VersionNumber string `json:"version_number"`
	VersionType   string `json:"version_type"`
	DatePublished string `json:"date_published"`
	Files         []mrFile
	Loaders       []string
	GameVersions  []string `json:"game_versions"`
	Dependencies  []struct {
		VersionID      string `json:"version_id"`
		ProjectID      string `json:"project_id"`
		DependencyType string `json:"dependency_type"`
	}
}

// file es el .jar principal; ok es false si no hay uno que se pueda verificar.
func (v mrVersion) file() (f mrFile, ok bool) {
	for _, x := range v.Files {
		if u, err := url.Parse(x.URL); err != nil || !modLinkOK(u) || len(x.Hashes.SHA512) != 128 || !strings.HasSuffix(x.Filename, ".jar") {
			continue
		}
		if !ok || x.Primary {
			f, ok = x, true
		}
	}
	return
}

// jarName adapta el nombre de Modrinth a los que admite mcserv.
func (v mrVersion) jarName(f mrFile) string {
	if n := badNameRe.ReplaceAllString(f.Filename, "_"); validJar(n) {
		return n
	}
	return v.ID + ".jar"
}

func validMod(n string) bool { return validJar(strings.TrimSuffix(n, modOff)) }

// target es para qué se buscan mods: la versión exacta de Minecraft y los cargadores que valen.
type target struct {
	game    string
	loaders []string
}

func targetOf(d string, c Config) (t target, err error) {
	if t.loaders = kinds[c.Kind].loaders; t.loaders == nil {
		return t, errVanilla
	}
	if t.game = mcVersion(d, c); t.game == "" {
		return t, errors.New("no sé qué versión de Minecraft usa este servidor: enciéndelo una vez")
	}
	return t, nil
}

func (t target) fits(v mrVersion) bool {
	return slices.Contains(v.GameVersions, t.game) && slices.ContainsFunc(t.loaders, func(l string) bool { return slices.Contains(v.Loaders, l) })
}

// modrinth consulta la API; con body hace un POST.
func modrinth(ctx context.Context, path string, params url.Values, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	method, rd := "GET", io.Reader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		method, rd = "POST", bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, modrinthAPI+path+"?"+params.Encode(), rd)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/json")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("no pude consultar Modrinth: %w", err)
	}
	defer r.Body.Close()
	switch r.StatusCode {
	case 200:
		return json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(out)
	case http.StatusTooManyRequests:
		return errors.New("Modrinth pide esperar un minuto antes de seguir")
	}
	return fmt.Errorf("Modrinth respondió %s", r.Status)
}

func quoted(v ...string) string { b, _ := json.Marshal(v); return string(b) }

// latest es la versión más nueva que sirve; prefiere las estables. ok es false si no hay ninguna.
func latest(ctx context.Context, t target, project string) (v mrVersion, ok bool, err error) {
	var vs []mrVersion
	err = modrinth(ctx, "/project/"+url.PathEscape(project)+"/version", url.Values{"loaders": {quoted(t.loaders...)}, "game_versions": {quoted(t.game)}}, nil, &vs)
	for _, x := range vs { // de la más nueva a la más vieja
		if _, has := x.file(); has && (!ok || v.VersionType != "release" && x.VersionType == "release") {
			v, ok = x, true
		}
	}
	return
}

func titles(ctx context.Context, ids []string) map[string]string {
	var ps []struct{ ID, Title string }
	m := map[string]string{}
	if len(ids) > 0 {
		modrinth(ctx, "/projects", url.Values{"ids": {quoted(ids...)}}, nil, &ps) // sin títulos se enseña el identificador
	}
	for _, id := range ids {
		m[id] = id
	}
	for _, p := range ps {
		m[p.ID] = p.Title
	}
	return m
}

type installedMod struct {
	file, hash string
	v          mrVersion // ID vacío: Modrinth no lo conoce
}

func (m installedMod) on() bool { return !strings.HasSuffix(m.file, modOff) }

func sha512Of(p string) (string, error) {
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	key := fmt.Sprint(p, st.Size(), st.ModTime().UnixNano())
	if h, ok := hashed.Load(key); ok {
		return h.(string), nil
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	s := hex.EncodeToString(h.Sum(nil))
	hashed.Store(key, s)
	return s, nil
}

func identify(ctx context.Context, d string, c Config) (ms []installedMod, err error) {
	var hashes []string
	for _, f := range listMods(d, c) {
		h, err := sha512Of(filepath.Join(d, c.ModsDir(), f.Name))
		if err != nil {
			return nil, err
		}
		ms, hashes = append(ms, installedMod{file: f.Name, hash: h}), append(hashes, h)
	}
	if len(ms) == 0 {
		return ms, nil
	}
	found := map[string]mrVersion{}
	if err := modrinth(ctx, "/version_files", nil, map[string]any{"hashes": hashes, "algorithm": "sha512"}, &found); err != nil {
		return nil, err
	}
	for i := range ms {
		ms[i].v = found[ms[i].hash]
	}
	return ms, nil
}

// change es una versión que se va a poner; old es el archivo que sustituye ("" si es nueva).
type change struct {
	v      mrVersion
	old    string
	direct *mrFile // descarga ya comprobada que no viene de Modrinth
}

func (ch change) file() (mrFile, bool) {
	if ch.direct != nil {
		return *ch.direct, true
	}
	return ch.v.file()
}

// resolve añade a los cambios pedidos las dependencias obligatorias que falten y rechaza lo incompatible.
func resolve(ctx context.Context, t target, plan []change, have []installedMod) ([]change, error) {
	final := map[string]mrVersion{} // lo que quedará activo
	off := map[string]bool{}
	for _, m := range have {
		if m.v.ID == "" || slices.ContainsFunc(plan, func(ch change) bool { return ch.old == m.file }) {
			continue
		}
		if m.on() {
			final[m.v.ProjectID] = m.v
		} else {
			off[m.v.ProjectID] = true
		}
	}
	for _, ch := range plan {
		if strings.HasSuffix(ch.old, modOff) {
			off[ch.v.ProjectID] = true
		} else {
			final[ch.v.ProjectID] = ch.v
		}
	}
	name := func(id string) string { return titles(ctx, []string{id})[id] }
	for i := 0; i < len(plan); i++ {
		by := plan[i].v
		if off[by.ProjectID] {
			continue // está desactivado: no necesita nada hasta que se active
		}
		for _, dep := range by.Dependencies {
			if dep.DependencyType != "required" {
				continue
			}
			var v mrVersion
			var ok bool
			if dep.VersionID != "" {
				if err := modrinth(ctx, "/version/"+url.PathEscape(dep.VersionID), nil, nil, &v); err != nil {
					return nil, err
				}
				_, ok = v.file()
				ok = ok && t.fits(v)
				dep.ProjectID = v.ProjectID
			}
			if _, has := final[dep.ProjectID]; has || dep.ProjectID == "" {
				continue
			}
			if off[dep.ProjectID] {
				return nil, fmt.Errorf("%s necesita %s, que tienes desactivado: actívalo primero", name(by.ProjectID), name(dep.ProjectID))
			}
			if !ok {
				var err error
				if v, ok, err = latest(ctx, t, dep.ProjectID); err != nil {
					return nil, err
				}
			}
			if !ok {
				return nil, fmt.Errorf("%s necesita %s, que no tiene versión para Minecraft %s", name(by.ProjectID), name(dep.ProjectID), t.game)
			}
			plan, final[v.ProjectID] = append(plan, change{v: v}), v
		}
	}
	touched := func(id string) bool {
		return slices.ContainsFunc(plan, func(ch change) bool { return ch.v.ProjectID == id })
	}
	for id, v := range final {
		for _, dep := range v.Dependencies {
			other, has := final[dep.ProjectID]
			if dep.DependencyType == "incompatible" && has && dep.ProjectID != id && (dep.VersionID == "" || dep.VersionID == other.ID) && (touched(id) || touched(dep.ProjectID)) {
				return nil, fmt.Errorf("%s y %s son incompatibles, según Modrinth", name(id), name(dep.ProjectID))
			}
		}
	}
	return plan, nil
}

// modsLocked reserva el servidor para tocar la carpeta de mods. Con off exige que esté apagado:
// cambiar o quitar un .jar en uso puede romper el servidor, y en Windows falla a medias.
func modsLocked(d string, off bool, f func() error) error {
	unlock, err := lock(d)
	if err != nil {
		return err
	}
	defer unlock()
	if _, up := pidOf(d); up && off {
		return errors.New("apaga el servidor para hacer este cambio")
	}
	return f()
}

// linkOrCopy: un enlace no ocupa disco, y los cambios de mcserv nunca escriben sobre un .jar que ya existe.
// shortcut: si un plugin sobrescribe su propio .jar cambia también la copia; copiar siempre si llega a pasar.
func linkOrCopy(src, dst string) error {
	if os.Link(src, dst) == nil {
		return nil
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(dst, f)
}

// linkMods lleva los .jar de src a dst.
func linkMods(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	ents, err := os.ReadDir(src)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range ents {
		if e.Type().IsRegular() && validMod(e.Name()) {
			if err := linkOrCopy(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// snapMods guarda los .jar actuales antes de un cambio y devuelve la carpeta. Solo los .jar: ni datos ni configuraciones.
func snapMods(d string, c Config, why string) (string, error) {
	base := filepath.Join(d, modSnaps)
	tmp := filepath.Join(base, ".tmp") // se renombra al final: una copia a medias no debe poder restaurarse
	os.RemoveAll(tmp)
	if err := linkMods(filepath.Join(d, c.ModsDir()), tmp); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, snapNote), []byte(why), 0o644); err != nil {
		return "", err
	}
	at := time.Now()
	dst := filepath.Join(base, at.Format("20060102-150405.000"))
	for _, err := os.Lstat(dst); err == nil; _, err = os.Lstat(dst) { // dos cambios en el mismo milisegundo
		at = at.Add(time.Millisecond)
		dst = filepath.Join(base, at.Format("20060102-150405.000"))
	}
	if err := os.Rename(tmp, dst); err != nil {
		return "", err
	}
	all := modHistory(d)
	for i := keepSnaps; i < len(all); i++ {
		os.RemoveAll(filepath.Join(base, all[i].ID))
	}
	return dst, nil
}

type modSnap struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Why   string    `json:"why"`
	Count int       `json:"count"`
}

// modHistory va de la copia más nueva a la más vieja.
func modHistory(d string) []modSnap {
	out := []modSnap{}
	ents, _ := os.ReadDir(filepath.Join(d, modSnaps))
	for _, e := range ents {
		if !modSnapRe.MatchString(e.Name()) {
			continue
		}
		at, _ := time.ParseInLocation("20060102-150405.000", e.Name(), time.Local)
		why, _ := os.ReadFile(filepath.Join(d, modSnaps, e.Name(), snapNote))
		files, _ := os.ReadDir(filepath.Join(d, modSnaps, e.Name()))
		out = append(out, modSnap{e.Name(), at, string(why), max(0, len(files)-1)})
	}
	slices.Reverse(out)
	return out
}

// swapMods deja en la carpeta de mods exactamente los .jar de src.
func swapMods(d string, c Config, src string) error {
	for _, f := range listMods(d, c) {
		if err := os.Remove(filepath.Join(d, c.ModsDir(), f.Name)); err != nil {
			return err
		}
	}
	return linkMods(src, filepath.Join(d, c.ModsDir()))
}

func restoreMods(d string, c Config, id string) error {
	if !modSnapRe.MatchString(id) || c.ModsDir() == "" {
		return errBadRequest
	}
	return modsLocked(d, true, func() error {
		stage := filepath.Join(d, modStage) // la copia nueva puede jubilar justo la que se restaura
		os.RemoveAll(stage)
		defer os.RemoveAll(stage)
		src := filepath.Join(d, modSnaps, id)
		if _, err := os.Stat(src); err != nil {
			return errors.New("esa copia ya no existe")
		}
		if err := linkMods(src, stage); err != nil {
			return err
		}
		snap, err := snapMods(d, c, "volver a una copia anterior")
		if err != nil {
			return err
		}
		if err := swapMods(d, c, stage); err != nil {
			return errors.Join(err, swapMods(d, c, snap))
		}
		return nil
	})
}

func toggleMod(d string, c Config, file string) error {
	if !validMod(file) || c.ModsDir() == "" {
		return errBadRequest
	}
	to, why := file+modOff, "desactivar "+file
	if strings.HasSuffix(file, modOff) {
		to = strings.TrimSuffix(file, modOff)
		why = "activar " + to
	}
	return modsLocked(d, true, func() error {
		dir := filepath.Join(d, c.ModsDir())
		if _, err := os.Lstat(filepath.Join(dir, to)); err == nil {
			return fmt.Errorf("ya hay un archivo llamado %s", to)
		}
		if _, err := snapMods(d, c, why); err != nil {
			return err
		}
		return os.Rename(filepath.Join(dir, file), filepath.Join(dir, to))
	})
}

func removeMod(d string, c Config, file string) error {
	if !validMod(file) || c.ModsDir() == "" {
		return errBadRequest
	}
	return modsLocked(d, false, func() error {
		if _, err := snapMods(d, c, "quitar "+file); err != nil {
			return err
		}
		return os.Remove(filepath.Join(d, c.ModsDir(), file))
	})
}

// applyMods descarga y verifica todo antes de tocar nada; si algo falla al colocarlo, vuelve a lo que había.
func applyMods(ctx context.Context, d string, c Config, plan []change, why string, progress func(done, total int64)) error {
	stage := filepath.Join(d, modStage)
	os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return err
	}
	var done, total int64
	replaces := false
	for _, ch := range plan {
		f, _ := ch.file()
		total += f.Size
		replaces = replaces || ch.old != ""
	}
	for i, ch := range plan {
		f, ok := ch.file()
		if !ok {
			return errors.New("Modrinth devolvió una descarga que no puedo verificar")
		}
		if err := downloadVerified(ctx, f.URL, filepath.Join(stage, strconv.Itoa(i)), f.Hashes.SHA512, f.Size, func(n, _ int64) { progress(done+n, total) }); err != nil {
			return err
		}
		done += f.Size
	}
	return modsLocked(d, replaces, func() error {
		dir := filepath.Join(d, c.ModsDir())
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		snap, err := snapMods(d, c, why)
		if err != nil {
			return err
		}
		put := func(i int, ch change) error {
			f, _ := ch.file()
			to := ch.v.jarName(f)
			if strings.HasSuffix(ch.old, modOff) {
				to += modOff
			}
			if _, err := os.Lstat(filepath.Join(dir, to)); err == nil && to != ch.old {
				return fmt.Errorf("ya hay un archivo llamado %s", to)
			}
			from := filepath.Join(stage, strconv.Itoa(i))
			if err := os.Chmod(from, 0o644); err != nil {
				return err
			}
			if err := os.Rename(from, filepath.Join(dir, to)); err != nil {
				return err
			}
			if ch.old != "" && ch.old != to {
				return os.Remove(filepath.Join(dir, ch.old))
			}
			return nil
		}
		for i, ch := range plan {
			if err := put(i, ch); err != nil {
				return errors.Join(err, swapMods(d, c, snap))
			}
		}
		return nil
	})
}

// installDeps instala lo que piden los archivos añadidos a mano y avisa de los que no son para este servidor.
func installDeps(ctx context.Context, d string, c Config, progress func(done, total int64)) ([]string, error) {
	t, err := targetOf(d, c)
	if err != nil {
		return nil, err
	}
	have, err := identify(ctx, d, c)
	if err != nil {
		return nil, err
	}
	var plan []change
	var warn []string
	for _, m := range have {
		if m.v.ID == "" || !m.on() {
			continue
		}
		plan = append(plan, change{v: m.v, old: m.file})
		if !t.fits(m.v) {
			warn = append(warn, fmt.Sprintf("Ojo: según Modrinth, %s no es para %s %s y puede fallar", m.file, c.Kind, t.game))
		}
	}
	n := len(plan)
	if plan, err = resolve(ctx, t, plan, have); err != nil {
		return nil, err
	}
	if plan = plan[n:]; len(plan) == 0 {
		return append(warn, "No falta nada que Modrinth conozca"), nil
	}
	names := strings.Join(planNames(ctx, plan), ", ")
	if err := applyMods(ctx, d, c, plan, "instalar "+names, progress); err != nil {
		return nil, err
	}
	return append(warn, "Instalado lo que faltaba: "+names), nil
}

func installMod(ctx context.Context, d string, c Config, project string, progress func(done, total int64)) ([]string, error) {
	t, err := targetOf(d, c)
	if err != nil {
		return nil, err
	}
	have, err := identify(ctx, d, c)
	if err != nil {
		return nil, err
	}
	v, ok, err := latest(ctx, t, project)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("no hay versión para Minecraft %s", t.game)
	}
	if slices.ContainsFunc(have, func(m installedMod) bool { return m.v.ProjectID == v.ProjectID }) {
		return nil, errors.New("ya está instalado")
	}
	plan, err := resolve(ctx, t, []change{{v: v}}, have)
	if err != nil {
		return nil, err
	}
	names := planNames(ctx, plan)
	if err := applyMods(ctx, d, c, plan, "instalar "+names[0], progress); err != nil {
		return nil, err
	}
	msg := "Instalado " + names[0] + " " + v.VersionNumber
	if v.VersionType != "release" {
		msg += " (versión de prueba: no hay estable)"
	}
	if len(names) > 1 {
		msg += ", junto con lo que necesita: " + strings.Join(names[1:], ", ")
	}
	return []string{msg}, nil
}

func planNames(ctx context.Context, plan []change) (names []string) {
	var ids []string
	for _, ch := range plan {
		ids = append(ids, ch.v.ProjectID)
	}
	m := titles(ctx, ids)
	for _, id := range ids {
		names = append(names, m[id])
	}
	return
}

type modInfo struct {
	File    string `json:"file"`
	Title   string `json:"title"`
	Project string `json:"project"`
	Version string `json:"version"`
	Update  string `json:"update"` // versión nueva; "" si está al día
	next    mrVersion
}

// checkMods reconoce lo instalado y busca versiones nuevas. Devuelve también lo reconocido, para resolver.
func checkMods(ctx context.Context, d string, c Config) (infos []modInfo, have []installedMod, err error) {
	t, err := targetOf(d, c)
	if err != nil {
		return nil, nil, err
	}
	if have, err = identify(ctx, d, c); err != nil {
		return nil, nil, err
	}
	var hashes, ids []string
	for _, m := range have {
		if m.v.ID != "" {
			hashes, ids = append(hashes, m.hash), append(ids, m.v.ProjectID)
		}
	}
	next := map[string]mrVersion{}
	if len(hashes) > 0 {
		if err := modrinth(ctx, "/version_files/update", nil, map[string]any{"hashes": hashes, "algorithm": "sha512", "loaders": t.loaders, "game_versions": []string{t.game}}, &next); err != nil {
			return nil, nil, err
		}
	}
	names := titles(ctx, ids)
	infos = []modInfo{}
	for _, m := range have {
		i := modInfo{File: m.file, Title: names[m.v.ProjectID], Project: m.v.ProjectID, Version: m.v.VersionNumber}
		n := next[m.hash]
		if n.ID != "" && n.VersionType != "release" && m.v.VersionType == "release" { // no pasar de estable a prueba
			if n, _, err = latest(ctx, t, m.v.ProjectID); err != nil {
				return nil, nil, err
			}
			if n.VersionType != "release" {
				n = mrVersion{}
			}
		}
		if _, ok := n.file(); ok && n.ID != m.v.ID && n.DatePublished > m.v.DatePublished {
			i.Update, i.next = n.VersionNumber, n
		}
		infos = append(infos, i)
	}
	return infos, have, nil
}

func updateMods(ctx context.Context, d string, c Config, files []string, progress func(done, total int64)) ([]string, error) {
	t, err := targetOf(d, c)
	if err != nil {
		return nil, err
	}
	infos, have, err := checkMods(ctx, d, c)
	if err != nil {
		return nil, err
	}
	var plan []change
	for _, i := range infos {
		if i.Update != "" && slices.Contains(files, i.File) {
			plan = append(plan, change{v: i.next, old: i.File})
		}
	}
	if len(plan) == 0 {
		return []string{"No había nada que actualizar"}, nil
	}
	if plan, err = resolve(ctx, t, plan, have); err != nil {
		return nil, err
	}
	names := strings.Join(planNames(ctx, plan), ", ")
	return []string{"Actualizado: " + names}, applyMods(ctx, d, c, plan, "actualizar "+names, progress)
}

type modHit struct {
	ID          string `json:"project_id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Author      string `json:"author"`
	Icon        string `json:"icon_url"`
	Downloads   int    `json:"downloads"`
	Installed   bool   `json:"installed"`
}

func searchMods(ctx context.Context, d string, c Config, query string, offset int) (any, error) {
	t, err := targetOf(d, c)
	if err != nil {
		return nil, err
	}
	kind := "mod"
	if c.ModsDir() == "plugins" {
		kind = "plugin"
	}
	var loaders []string
	for _, l := range t.loaders {
		loaders = append(loaders, "categories:"+l)
	}
	facets, _ := json.Marshal([][]string{{"project_type:" + kind}, loaders, {"versions:" + t.game}, {"server_side:required", "server_side:optional"}})
	var res struct {
		Hits  []modHit
		Total int `json:"total_hits"`
	}
	if err := modrinth(ctx, "/search", url.Values{"query": {query}, "facets": {string(facets)}, "limit": {"20"}, "offset": {strconv.Itoa(max(0, offset))}}, nil, &res); err != nil {
		return nil, err
	}
	have, err := identify(ctx, d, c)
	if err != nil {
		return nil, err
	}
	for i := range res.Hits {
		res.Hits[i].Installed = slices.ContainsFunc(have, func(m installedMod) bool { return m.v.ProjectID == res.Hits[i].ID })
	}
	return map[string]any{"hits": res.Hits, "total": res.Total, "game": t.game}, nil
}

func modRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	get := func(path string, f func(r *http.Request, d string, c Config) (any, error)) {
		mux.HandleFunc(path, guard(func(w http.ResponseWriter, r *http.Request) {
			d, c, ok := srv(w, r.URL.Query().Get("name"))
			if !ok {
				return
			}
			v, err := f(r, d, c)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			reply(w, v)
		}))
	}
	get("/api/mods", func(_ *http.Request, d string, c Config) (any, error) {
		return map[string]any{"dir": c.ModsDir(), "files": listMods(d, c), "history": modHistory(d)}, nil
	})
	get("/api/mods/search", func(r *http.Request, d string, c Config) (any, error) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		return searchMods(r.Context(), d, c, r.URL.Query().Get("q"), offset)
	})
	get("/api/mods/check", func(r *http.Request, d string, c Config) (any, error) { // solo cuando se pide
		infos, _, err := checkMods(r.Context(), d, c)
		return infos, err
	})
	get("/api/mods/status", func(r *http.Request, _ string, _ Config) (any, error) {
		jobMu.Lock()
		defer jobMu.Unlock()
		if j := jobs["mods/"+r.URL.Query().Get("name")]; j != nil {
			return *j, nil
		}
		return nil, nil
	})
	type req struct {
		Name, Project, File, ID string
		Files                   []string
	}
	post := func(path string, f func(q req, d string, c Config) error) {
		mux.HandleFunc(path, guard(func(w http.ResponseWriter, r *http.Request) {
			var q req
			if !readBody(w, r, &q) {
				return
			}
			d, c, ok := srv(w, q.Name)
			if !ok {
				return
			}
			if err := f(q, d, c); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			reply(w, map[string]any{"ok": true})
		}))
	}
	begin := func(name string, run func(context.Context, func(int64, int64)) ([]string, error)) error {
		if !startJob("mods/"+name, "", run) {
			return errBusy
		}
		return nil
	}
	post("/api/mods/install", func(q req, d string, c Config) error {
		if !projectRe.MatchString(q.Project) {
			return errBadRequest
		}
		return begin(q.Name, func(ctx context.Context, p func(int64, int64)) ([]string, error) {
			return installMod(ctx, d, c, q.Project, p)
		})
	})
	get("/api/mods/github", func(r *http.Request, _ string, _ Config) (any, error) {
		repo, rel, err := githubJars(r.Context(), r.URL.Query().Get("repo"))
		return map[string]any{"repo": repo, "tag": rel.Tag, "pre": rel.Pre, "files": rel.Assets}, err
	})
	post("/api/mods/github/install", func(q req, d string, c Config) error {
		if c.ModsDir() == "" {
			return errVanilla
		}
		return begin(q.Name, func(ctx context.Context, p func(int64, int64)) ([]string, error) {
			return installGithub(ctx, d, c, q.Project, q.File, p)
		})
	})
	post("/api/mods/deps", func(q req, d string, c Config) error {
		return begin(q.Name, func(ctx context.Context, p func(int64, int64)) ([]string, error) { return installDeps(ctx, d, c, p) })
	})
	post("/api/mods/geyser", func(q req, d string, c Config) error {
		return begin(q.Name, func(ctx context.Context, p func(int64, int64)) ([]string, error) { return installGeyser(ctx, d, c, p) })
	})
	post("/api/mods/update", func(q req, d string, c Config) error {
		if _, up := pidOf(d); up { // decirlo antes de descargar nada
			return errors.New("apaga el servidor para actualizar")
		}
		return begin(q.Name, func(ctx context.Context, p func(int64, int64)) ([]string, error) {
			return updateMods(ctx, d, c, q.Files, p)
		})
	})
	post("/api/mods/cancel", func(q req, _ string, _ Config) error { cancelJob("mods/" + q.Name); return nil })
	post("/api/mods/toggle", func(q req, d string, c Config) error { return toggleMod(d, c, q.File) })
	post("/api/mods/delete", func(q req, d string, c Config) error { return removeMod(d, c, q.File) })
	post("/api/mods/restore", func(q req, d string, c Config) error { return restoreMods(d, c, q.ID) })
}
