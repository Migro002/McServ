package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Vigilante del log: lleva la lista de jugadores y guarda copias de su archivo de inventario
// (<mundo>/players/data/<uuid>.dat desde Minecraft 26.1, <mundo>/playerdata/ en versiones anteriores).

const (
	keepOld    = 5 * time.Minute // la copia anterior se borra 5 min después de una nueva
	keepDeaths = 10              // copias de muerte por jugador: no caducan, porque quien muere puede avisar tarde
	stampFmt   = "20060102-150405"
)

var (
	// vanilla y Fabric: "[12:00:00] [Server thread/INFO]: msg"; Paper: "[12:00:00 INFO]: msg"
	infoRe    = regexp.MustCompile(`^\[(?:\d\d[^\s\]]{3,6}\d{4} )?\d\d:\d\d:\d\d(?:\.\d+)?(?: INFO\]|\] \[[^\]/]*/INFO\](?: \[[^\]]*\])?): (.*)$`) // Forge y NeoForge añaden la fecha y quién escribe
	bedInfoRe = regexp.MustCompile(`^(?:NO LOG FILE! - )?\[\d{4}-\d\d-\d\d \d\d:\d\d:\d\d:\d+ INFO\] (.*)$`)
	ansiRe    = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	colorRe   = regexp.MustCompile(`[§?\x{FFFD}][0-9a-fk-or]`) // Forge viejo deja los colores; Java 8 puede escribir § como ?
	uuidRe    = regexp.MustCompile(`^UUID of player (\.?\w{1,16}) is ([0-9a-f-]{36})$`)
	floodRe   = regexp.MustCompile(`^(?:\[floodgate\] )?Floodgate player (?:who is )?logged in as (\.\w{1,16}) (?:joined \(UUID: )?([0-9a-f-]{36})`)
	joinRe    = regexp.MustCompile(`^(\.?\w{1,16}) joined the game$`)
	leaveRe   = regexp.MustCompile(`^(\.?\w{1,16}) left the game$`)
	// shortcut: la muerte se detecta como "línea que empieza con un jugador conectado" menos los mensajes
	// conocidos que no son muertes; un mensaje raro de un plugin solo causa una copia de más.
	deathRe  = regexp.MustCompile(`^(\.?\w{1,16}) (.+)$`)
	notDeath = regexp.MustCompile(`^(lost connection|has |moved |issued server command|was kicked|joined|left)`)
	backupRe = regexp.MustCompile(`^\d{8}-\d{6}-(join|death|leave)\.dat$`)
	playerRe = regexp.MustCompile(`^\.?\w{1,16}$`) // Floodgate pone un punto a los de Bedrock
	uuidOnly = regexp.MustCompile(`^[0-9a-f-]{36}$`)
)

type Player struct {
	UUID   string    `json:"uuid"`
	Online bool      `json:"online"`
	Last   time.Time `json:"last"` // última entrada o salida
}

type Backup struct {
	File string    `json:"file"`
	At   time.Time `json:"at"`
	Why  string    `json:"why"` // join, death o leave
}

type playerRow struct {
	Name    string    `json:"name"`
	Online  bool      `json:"online"`
	Last    time.Time `json:"last"`
	Backups []Backup  `json:"backups"`
}

var playersMu sync.Mutex // players.json lo tocan el vigilante y la UI

func loadPlayers(d string) map[string]Player {
	m := map[string]Player{}
	if b, err := os.ReadFile(filepath.Join(d, "players.json")); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

func savePlayers(d string, m map[string]Player) {
	b, _ := json.MarshalIndent(m, "", " ")
	p := filepath.Join(d, "players.json")
	if os.WriteFile(p+".tmp", b, 0o644) == nil {
		os.Rename(p+".tmp", p)
	}
}

type ev struct{ Kind, Name, UUID string } // UUID: en Bedrock, el xuid

// infoMsg devuelve el mensaje de una línea INFO ("" si no lo es). El chat siempre empieza por otra cosa
// ("<Steve> …"), así que mirar cómo empieza el mensaje evita que un jugador finja avisos del servidor.
func infoMsg(line string) string {
	line = ansiRe.ReplaceAllString(strings.TrimSpace(line), "")
	if m := bedInfoRe.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	m := infoRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return strings.TrimPrefix(colorRe.ReplaceAllString(m[1], ""), "System chat: ") // lo antepone Minecraft 26.4
}

// parseEvent interpreta una línea del log. online dice si un nombre es un jugador conectado.
func parseEvent(line string, online func(string) bool) ev {
	msg := infoMsg(line)
	if e, ok := bedrockEvent(msg); ok {
		return e
	}
	if g := uuidRe.FindStringSubmatch(msg); g != nil {
		return ev{"uuid", g[1], g[2]}
	}
	if g := floodRe.FindStringSubmatch(msg); g != nil {
		return ev{"uuid", g[1], g[2]}
	}
	if g := joinRe.FindStringSubmatch(msg); g != nil {
		return ev{"join", g[1], ""}
	}
	if g := leaveRe.FindStringSubmatch(msg); g != nil {
		return ev{"leave", g[1], ""}
	}
	if g := deathRe.FindStringSubmatch(msg); g != nil && online(g[1]) && !notDeath.MatchString(g[2]) {
		return ev{"death", g[1], ""}
	}
	return ev{}
}

func cachedUUID(d, name string) string {
	var c []struct{ Name, UUID string }
	b, _ := os.ReadFile(filepath.Join(d, "usercache.json"))
	json.Unmarshal(b, &c)
	for _, e := range c {
		if e.Name == name && uuidOnly.MatchString(e.UUID) {
			return e.UUID
		}
	}
	return ""
}

// apply procesa una línea sobre ps (modificándolo) y lanza los respaldos. Devuelve si ps cambió.
func apply(d string, ps map[string]Player, line string) bool {
	e := parseEvent(line, func(n string) bool { return ps[n].Online })
	if e.Kind == "" {
		return false
	}
	p := ps[e.Name]
	if e.UUID != "" {
		p.UUID = e.UUID
	} else if p.UUID == "" {
		p.UUID = cachedUUID(d, e.Name)
	}
	changed := true
	switch e.Kind {
	case "uuid":
	case "join":
		p.Online, p.Last = true, time.Now()
		snapshot(d, e.Name, p.UUID, "join")
	case "leave":
		p.Online, p.Last = false, time.Now()
		// el servidor anuncia la salida un instante antes de guardar al jugador
		name, uuid := e.Name, p.UUID
		time.AfterFunc(2*time.Second, func() { snapshot(d, name, uuid, "leave") })
	case "death":
		// shortcut: al morir el inventario ya cayó al suelo; la copia es el último guardado del servidor
		// (autoguardado cada ~5 min). Para algo más fresco haría falta un plugin o mod.
		snapshot(d, e.Name, p.UUID, "death")
		changed = false
	}
	if changed {
		ps[e.Name] = p
	}
	return changed
}

func levelName(d string) string {
	b, _ := os.ReadFile(filepath.Join(d, "server.properties"))
	if m := regexp.MustCompile(`(?m)^level-name=(.+)$`).FindSubmatch(b); m != nil {
		return strings.TrimSpace(string(m[1]))
	}
	return "world"
}

// playerDir es la carpeta con los <uuid>.dat del mundo ("" si no existe ninguna).
func playerDir(d string) string {
	for _, rel := range []string{"players/data", "playerdata"} {
		p := filepath.Join(d, levelName(d), rel)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

func snapshot(d, name, uuid, why string) error {
	pd := playerDir(d)
	if pd == "" || !uuidOnly.MatchString(uuid) || !playerRe.MatchString(name) {
		return fmt.Errorf("sin datos del jugador")
	}
	in, err := os.Open(filepath.Join(pd, uuid+".dat"))
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFile(filepath.Join(d, "respaldos", name, time.Now().Format(stampFmt)+"-"+why+".dat"), in)
}

func stamp(path string) (time.Time, bool) {
	b := filepath.Base(path)
	if len(b) < 15 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(stampFmt, b[:15], time.Local)
	return t, err == nil
}

// datFiles lista las copias por fecha. Sin filepath.Glob: un servidor puede llamarse "amigos [mods]".
func datFiles(dir string) (fs []string) {
	ents, _ := os.ReadDir(dir) // ya viene ordenado
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".dat") {
			fs = append(fs, filepath.Join(dir, e.Name()))
		}
	}
	return
}

// sweep borra cada copia cuya siguiente copia ya tiene 5 minutos o más, salvo las últimas keepDeaths muertes.
func sweep(d string, now time.Time) {
	dirs, _ := os.ReadDir(filepath.Join(d, "respaldos"))
	for _, e := range dirs {
		fs := datFiles(filepath.Join(d, "respaldos", e.Name()))
		deaths := 0
		for i := len(fs) - 1; i >= 0; i-- { // de la más nueva a la más vieja
			if strings.HasSuffix(fs[i], "-death.dat") {
				if deaths++; deaths <= keepDeaths {
					continue
				}
			}
			if i+1 == len(fs) {
				continue // la más nueva siempre se queda
			}
			if t, ok := stamp(fs[i+1]); ok && now.Sub(t) >= keepOld {
				os.Remove(fs[i])
			}
		}
	}
}

func backups(d, name string) []Backup {
	fs := datFiles(filepath.Join(d, "respaldos", name))
	out := []Backup{}
	for i := len(fs) - 1; i >= 0; i-- {
		b := filepath.Base(fs[i])
		if t, ok := stamp(fs[i]); ok && backupRe.MatchString(b) {
			out = append(out, Backup{b, t, b[16 : len(b)-4]})
		}
	}
	return out
}

func playerRows(d string, up bool) []playerRow {
	playersMu.Lock()
	ps := loadPlayers(d)
	playersMu.Unlock()
	rows := []playerRow{}
	for name, p := range ps {
		if !p.Last.IsZero() && gamertagRe.MatchString(name) { // sin Last = intentó entrar pero nunca lo logró
			rows = append(rows, playerRow{name, p.Online && up, p.Last, backups(d, name)})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Online != rows[j].Online {
			return rows[i].Online
		}
		return rows[i].Last.After(rows[j].Last)
	})
	return rows
}

// restore devuelve al jugador (desconectado) el inventario de una copia.
func restore(d, name, file string) error {
	if !playerRe.MatchString(name) || !backupRe.MatchString(file) {
		return fmt.Errorf("petición inválida")
	}
	playersMu.Lock()
	defer playersMu.Unlock()
	p := loadPlayers(d)[name]
	if p.Online {
		return fmt.Errorf("%s está conectado: pídele que salga primero", name)
	}
	pd := playerDir(d)
	if pd == "" || !uuidOnly.MatchString(p.UUID) {
		return fmt.Errorf("no encuentro los datos de %s en el mundo", name)
	}
	in, err := os.Open(filepath.Join(d, "respaldos", name, file))
	if err != nil {
		return fmt.Errorf("esa copia ya no existe")
	}
	defer in.Close()
	dst := filepath.Join(pd, p.UUID+".dat")
	if err := writeFile(dst+".tmp", in); err != nil { // temporal + rename: un corte no deja el archivo a medias
		return err
	}
	return os.Rename(dst+".tmp", dst)
}

// posición y archivo leídos de cada latest.out; solo los toca el vigilante
var (
	offs   = map[string]int64{}
	logIDs = map[string]os.FileInfo{}
)

// feed lee lo nuevo del log de un servidor y lo procesa.
func feed(d, name string) {
	f, err := os.Open(filepath.Join(d, "latest.out"))
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	off := offs[name]
	if old := logIDs[name]; st.Size() < off || old != nil && !os.SameFile(old, st) {
		off = 0
	}
	f.Seek(off, io.SeekStart)
	logIDs[name] = st
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	n := bytes.LastIndexByte(b, '\n') + 1 // una línea a medias se lee en el siguiente ciclo
	if n == 0 && len(b) == 1<<20 {
		n = len(b) // una línea absurda no debe atascar la lectura
	}
	offs[name] = off + int64(n)
	if n == 0 {
		return
	}
	playersMu.Lock()
	defer playersMu.Unlock()
	ps, changed := loadPlayers(d), false
	for _, l := range strings.Split(string(b[:n]), "\n") {
		if apply(d, ps, l) {
			changed = true
		}
	}
	if changed {
		savePlayers(d, ps)
	}
}

// catchUp lee entero el log de un servidor que ya estaba encendido al abrir mcserv, para saber quién está
// dentro de verdad. Sin copias de inventario: esos momentos ya pasaron.
func catchUp(d, name string) {
	f, err := os.Open(filepath.Join(d, "latest.out"))
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	playersMu.Lock()
	defer playersMu.Unlock()
	was, ps := loadPlayers(d), loadPlayers(d)
	for n, p := range ps {
		p.Online = false
		ps[n] = p
	}
	var off int64
	for r := bufio.NewReader(f); ; {
		line, err := r.ReadString('\n')
		if err != nil {
			break // una línea a medias la lee feed
		}
		off += int64(len(line))
		e := parseEvent(line, func(string) bool { return false })
		if e.Kind == "" {
			continue
		}
		p := ps[e.Name]
		if e.UUID != "" {
			p.UUID = e.UUID
		}
		switch e.Kind {
		case "join", "leave":
			p.Online = e.Kind == "join"
			if p.UUID == "" {
				p.UUID = cachedUUID(d, e.Name)
			}
			if p.Last.IsZero() {
				p.Last = time.Now()
			}
		}
		ps[e.Name] = p
	}
	for n, p := range ps {
		if p.Online != was[n].Online {
			p.Last = time.Now() // la hora exacta no se sabe: fue con mcserv cerrado
			ps[n] = p
		}
	}
	savePlayers(d, ps)
	offs[name], logIDs[name] = off, st
}

// markOffline: si el servidor se apagó (o cayó), nadie sigue conectado.
func markOffline(d string) {
	playersMu.Lock()
	defer playersMu.Unlock()
	ps, changed := loadPlayers(d), false
	for n, p := range ps {
		if p.Online {
			p.Online, changed = false, true
			ps[n] = p
		}
	}
	if changed {
		savePlayers(d, ps)
	}
}

func serverNames() (names []string) {
	ents, _ := os.ReadDir(root())
	for _, e := range ents {
		if !validName(e.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(root(), e.Name(), "mcserv.json")); err == nil {
			names = append(names, e.Name())
		}
	}
	return
}

// watch corre mientras la interfaz está abierta; sin ella no hay lista de jugadores ni copias.
// Solo lee logs de servidores encendidos, y con todos apagados despierta cada 5 s.
func watch() {
	for _, name := range serverNames() {
		d := filepath.Join(root(), name)
		if _, up := pidOf(d); up {
			catchUp(d, name)
		} else if st, err := os.Stat(filepath.Join(d, "latest.out")); err == nil { // apagado: lo anterior ya pasó
			offs[name], logIDs[name] = st.Size(), st
		}
	}
	was := map[string]bool{}
	var swept time.Time
	for {
		busy, doSweep := false, time.Since(swept) >= 30*time.Second
		for _, name := range serverNames() {
			d := filepath.Join(root(), name)
			_, up := pidOf(d)
			before, known := was[name]
			if up || before {
				feed(d, name) // también una última vez al apagarse
			}
			if !up && (before || !known) {
				markOffline(d)
			}
			if doSweep {
				sweep(d, time.Now())
			}
			was[name], busy = up, busy || up
		}
		if doSweep {
			swept = time.Now()
		}
		if busy {
			time.Sleep(time.Second)
		} else {
			time.Sleep(5 * time.Second)
		}
	}
}
