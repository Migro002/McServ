package main

// Ajustes de server.properties desde la interfaz: qué opciones hay en cada versión, leerlas y guardarlas.

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type setting struct {
	Key     string      `json:"key"`
	Group   string      `json:"group"`
	Label   string      `json:"label"`
	Type    string      `json:"type"` // bool, int, text, area o select
	Default string      `json:"-"`
	Value   string      `json:"value"`
	Help    string      `json:"help,omitempty"`
	Min     int         `json:"min"`
	Max     int         `json:"max"`
	Options [][2]string `json:"options,omitempty"`
	since   string      // primera versión que la tiene; "" = todas
	until   string      // primera versión que ya no la tiene
	world   string      // desde esta versión solo cuenta al generar el mundo; "" = nunca
}

const always = "0"

var catalog = []setting{
	{Key: "difficulty", Group: "Partida", Label: "Dificultad", Type: "select", Default: "easy", Options: [][2]string{{"peaceful", "Pacífico"}, {"easy", "Fácil"}, {"normal", "Normal"}, {"hard", "Difícil"}}},
	{Key: "gamemode", Group: "Partida", Label: "Modo de juego", Type: "select", Default: "survival", Help: "Para jugadores nuevos: quien ya entró conserva el suyo.", Options: [][2]string{{"survival", "Supervivencia"}, {"creative", "Creativo"}, {"adventure", "Aventura"}, {"spectator", "Espectador"}}},
	{Key: "hardcore", Group: "Partida", Label: "Hardcore (una sola vida)", Type: "bool", Default: "false", Help: "Desde Minecraft 1.20.2, solo antes de crear el mundo.", world: "1.20.2"},
	{Key: "pvp", Group: "Partida", Label: "PvP (daño entre jugadores)", Type: "bool", Default: "true", until: "1.21.9"},
	{Key: "allow-flight", Group: "Partida", Label: "Permitir vuelo", Type: "bool", Default: "false", Help: "Sin esto se expulsa a quien vuele con un mod."},
	{Key: "spawn-protection", Group: "Partida", Label: "Protección del punto de aparición (bloques)", Type: "int", Default: "16", Max: 10000, Help: "0 la quita. Solo actúa si hay algún administrador."},

	{Key: "level-seed", Group: "Mundo", Label: "Semilla", Type: "text", Help: "Vacía: al azar.", world: always},
	{Key: "level-type", Group: "Mundo", Label: "Tipo de mundo", Type: "select", Default: "default", world: always, Options: [][2]string{{"default", "Normal"}, {"flat", "Plano"}, {"largebiomes", "Biomas grandes"}, {"amplified", "Amplificado"}}},
	{Key: "generate-structures", Group: "Mundo", Label: "Generar estructuras (aldeas, templos…)", Type: "bool", Default: "true", world: always},

	{Key: "motd", Group: "Servidor", Label: "Mensaje de la lista de servidores", Type: "area", Default: "A Minecraft Server"},
	{Key: "max-players", Group: "Servidor", Label: "Máximo de jugadores", Type: "int", Default: "20", Min: 1, Max: 10000},
	{Key: "player-idle-timeout", Group: "Servidor", Label: "Expulsar por inactividad (minutos)", Type: "int", Default: "0", Max: 10000, Help: "0: nunca.", since: "1.7"},
	{Key: "resource-pack", Group: "Servidor", Label: "Paquete de recursos (enlace directo al .zip)", Type: "text", since: "1.7"},
	{Key: "resource-pack-sha1", Group: "Servidor", Label: "SHA-1 del paquete (opcional)", Type: "text", Help: "Si cambias el enlace, cámbialo o bórralo.", since: "1.9"},
	{Key: "require-resource-pack", Group: "Servidor", Label: "Obligar a usar el paquete", Type: "bool", Default: "false", since: "1.17"},

	{Key: "view-distance", Group: "Rendimiento", Label: "Distancia de visión (chunks)", Type: "int", Default: "10", Min: 3, Max: 32, Help: "Menos gasta menos RAM y CPU."},
	{Key: "simulation-distance", Group: "Rendimiento", Label: "Distancia de simulación (chunks)", Type: "int", Default: "10", Min: 3, Max: 32, Help: "Hasta dónde se mueven animales, cultivos y máquinas.", since: "1.18"},
	{Key: "pause-when-empty-seconds", Group: "Rendimiento", Label: "Pausar cuando está vacío (segundos)", Type: "int", Default: "60", Min: -1, Max: 86400, Help: "0 o -1: nunca.", since: "1.21.2"},
}

// managed: claves que mcserv cambia en otro sitio y que romperían algo desde el editor avanzado.
var managed = []string{"server-port", "online-mode", "level-name", "white-list", "allow-list"}

// before compara versiones como 1.8.9, 1.21 y 26.1. Una desconocida cuenta como la más nueva.
func before(v, than string) bool {
	a, b := strings.Split(v, "."), strings.Split(than, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			n, err := strconv.Atoi(a[i])
			if err != nil {
				return false
			}
			x = n
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func worldExists(d string, c Config) bool {
	_, err := os.Stat(worldPath(d, c)) // la carpeta: Paper tarda en escribir level.dat
	return err == nil
}

func (s setting) available(v string, hasWorld bool) bool {
	return !(s.since != "" && before(v, s.since)) && !(s.until != "" && !before(v, s.until)) &&
		!(hasWorld && s.world != "" && !before(v, s.world))
}

// oldNumber: antes de 1.14 estas opciones se escriben con su número (el orden de Options es el del juego).
func (s setting) oldNumber(v string) bool {
	return (s.Key == "difficulty" || s.Key == "gamemode") && before(v, "1.14")
}

func (s setting) shown(val string) string {
	if s.Type == "select" {
		if n, err := strconv.Atoi(val); err == nil && n >= 0 && n < len(s.Options) {
			return s.Options[n][0]
		}
		val = strings.TrimPrefix(strings.ToLower(val), "minecraft:")
		if s.Key == "level-type" { // nombres desde 1.19; los clásicos se aceptan en todas
			switch val {
			case "normal":
				val = "default"
			case "large_biomes":
				val = "largebiomes"
			}
		}
	}
	return val
}

var sha1Re = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// stored valida un valor de la interfaz y devuelve cómo se escribe para esa versión.
func (s setting) stored(val, version string) (string, error) {
	bad := fmt.Errorf("valor no válido en «%s»", s.Label)
	switch s.Type {
	case "bool":
		if val != "true" && val != "false" {
			return "", bad
		}
	case "int":
		if n, err := strconv.Atoi(val); err != nil || n < s.Min || n > s.Max {
			return "", fmt.Errorf("«%s» debe estar entre %d y %d", s.Label, s.Min, s.Max)
		}
	case "select":
		i := slices.IndexFunc(s.Options, func(o [2]string) bool { return o[0] == val })
		if i < 0 {
			return "", bad
		}
		if s.oldNumber(version) {
			return strconv.Itoa(i), nil
		}
	}
	switch u, err := url.Parse(val); {
	case val == "":
	case s.Key == "resource-pack" && (err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == ""):
		return "", fmt.Errorf("el paquete de recursos necesita un enlace que empiece por http:// o https://")
	case s.Key == "server-public-ip" && net.ParseIP(val) == nil:
		return "", fmt.Errorf("%q no es una dirección IP", val)
	case s.Key == "server-name" && strings.Contains(val, ";"):
		return "", fmt.Errorf("el nombre no puede llevar punto y coma")
	case s.Key == "resource-pack-sha1" && !sha1Re.MatchString(val):
		return "", fmt.Errorf("el SHA-1 tiene 40 cifras hexadecimales")
	}
	return val, nil
}

type prop struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// propEscape: los servidores viejos leen el archivo como Latin-1, así que todo lo no ASCII va como \uXXXX.
func propEscape(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
		case r == ' ' && i == 0:
			b.WriteString(`\ `)
		case r < 0x20 || r > 0x7e:
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04X`, u)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func propUnescape(s string) string {
	var out []uint16
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\\' && i+1 < len(rs) {
			i++
			switch r = rs[i]; r {
			case 'n':
				r = '\n'
			case 't':
				r = '\t'
			case 'r', 'f':
				r = ' '
			case 'u':
				if i+4 < len(rs) {
					if n, err := strconv.ParseUint(string(rs[i+1:i+5]), 16, 16); err == nil {
						out = append(out, uint16(n)) // tal cual: un emoji son dos mitades seguidas
						i += 4
						continue
					}
				}
			}
		}
		out = append(out, utf16.Encode([]rune{r})...)
	}
	return string(utf16.Decode(out))
}

var propRe = regexp.MustCompile(`(?m)^[ \t]*([^#!\s=:][^\s=:]*)[ \t]*[=: \t][ \t]*(.*?)\r?$`)

// parseProps lee server.properties en orden; si una clave se repite vale la última, como en Java.
// shortcut: no une líneas cortadas con "\" al final; Minecraft no las escribe y solo saldrían a medias aquí.
func parseProps(b []byte) (ps []prop) {
	if !utf8.Valid(b) {
		rs := make([]rune, len(b))
		for i, c := range b {
			rs[i] = rune(c)
		}
		b = []byte(string(rs))
	}
	for _, m := range propRe.FindAllSubmatch(b, -1) {
		p := prop{propUnescape(string(m[1])), propUnescape(string(m[2]))}
		if i := slices.IndexFunc(ps, func(q prop) bool { return q.Key == p.Key }); i >= 0 {
			ps[i] = p
		} else {
			ps = append(ps, p)
		}
	}
	return
}

func readProps(d string, c Config) ([]byte, []prop) {
	b, _ := os.ReadFile(filepath.Join(d, "server.properties")) // si no existe, el servidor lo crea al arrancar
	if c.Kind == bedrock {                                     // UTF-8 tal cual, sin los escapes de Java
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		return b, parseProps(bytes.ReplaceAll(b, []byte(`\`), []byte(`\\`)))
	}
	return b, parseProps(b)
}

func propValue(ps []prop, key, def string) string {
	for _, p := range ps {
		if p.Key == key {
			return p.Value
		}
	}
	return def
}

// settingsOf devuelve las opciones de esta versión con su valor y, aparte, el resto del archivo.
func settingsOf(d string, c Config) (known []setting, rest []prop) {
	v, hasWorld := mcVersion(d, c), worldExists(d, c)
	_, ps := readProps(d, c)
	known, rest = []setting{}, []prop{}
	skip := slices.Clone(managed)
	opts := catalog
	if c.Kind == bedrock {
		opts, v = bedrockCatalog, "" // solo se admite la última: sin diferencias entre versiones
	}
	for _, s := range opts {
		skip = append(skip, s.Key)
		if s.available(v, hasWorld) {
			s.Value = s.shown(propValue(ps, s.Key, s.Default))
			known = append(known, s)
		}
	}
	for _, p := range ps {
		if !slices.Contains(skip, p.Key) {
			rest = append(rest, p)
		}
	}
	return
}

// applySettings guarda solo las claves recibidas; las demás líneas y los comentarios quedan como estaban.
func applySettings(d string, c Config, vals map[string]string) error {
	known, rest := settingsOf(d, c)
	v := mcVersion(d, c)
	b, _ := readProps(d, c)
	out := string(b)
	for key, val := range vals {
		if len(val) > 4096 || strings.ContainsRune(val, 0) {
			return fmt.Errorf("valor demasiado largo en %s", key)
		}
		if i := slices.IndexFunc(known, func(s setting) bool { return s.Key == key }); i >= 0 {
			var err error
			if val, err = known[i].stored(val, v); err != nil {
				return err
			}
		} else if !slices.ContainsFunc(rest, func(p prop) bool { return p.Key == key }) {
			return fmt.Errorf("este servidor no tiene la opción %s", key)
		}
		if c.Kind == bedrock {
			val = strings.Join(strings.Fields(val), " ") // una línea por opción
		} else {
			val = propEscape(val)
		}
		out = setProp(out, key, val)
	}
	return writeAtomic(filepath.Join(d, "server.properties"), []byte(out), 0o644)
}

var errMoving = errors.New("espera a que el servidor termine de encenderse o apagarse")

// quiet reserva el servidor y dice si está encendido. A medio encender, Minecraft reescribe estos archivos.
func quiet(d string) (up bool, unlock func(), err error) {
	if unlock, err = lock(d); err != nil {
		return
	}
	state, _, _ := status(d)
	if state == stStarting || state == stStopping {
		unlock()
		return false, nil, errMoving
	}
	return state == stUp, unlock, nil
}

func setIcon(d string, b []byte) error {
	p := filepath.Join(d, "server-icon.png")
	if len(b) == 0 {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	c, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width != 64 || c.Height != 64 {
		return fmt.Errorf("el icono debe ser un PNG de 64x64")
	}
	return writeAtomic(p, b, 0o644)
}

func settingsRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	get := func(path string, f func(d string, c Config) any) {
		mux.HandleFunc(path, guard(func(w http.ResponseWriter, r *http.Request) {
			if d, c, ok := srv(w, r.URL.Query().Get("name")); ok {
				reply(w, f(d, c))
			}
		}))
	}
	done := func(w http.ResponseWriter, err error) {
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}
	get("/api/settings", func(d string, c Config) any {
		known, rest := settingsOf(d, c)
		icon, _ := os.ReadFile(filepath.Join(d, "server-icon.png"))
		return map[string]any{"known": known, "rest": rest, "icon": base64.StdEncoding.EncodeToString(icon),
			"pvpRule": c.Kind != bedrock && !before(mcVersion(d, c), "1.21.9")} // desde ahí el PvP es una regla del mundo
	})
	mux.HandleFunc("/api/settings/save", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name   string
			Values map[string]string
		}
		if !readBody(w, r, &q) {
			return
		}
		d, c, ok := srv(w, q.Name)
		if !ok {
			return
		}
		_, unlock, err := quiet(d)
		if err == nil {
			defer unlock()
			err = applySettings(d, c, q.Values)
		}
		done(w, err)
	}))
	mux.HandleFunc("/api/settings/icon", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name string
			PNG  []byte // vacío = quitarlo
		}
		if !readBody(w, r, &q) {
			return
		}
		if d, _, ok := srv(w, q.Name); ok {
			done(w, setIcon(d, q.PNG))
		}
	}))
	get("/api/people", func(d string, c Config) any { return peopleOf(d, c) })
	mux.HandleFunc("/api/people/set", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name, List, Who string
			Add             bool
		}
		if !readBody(w, r, &q) {
			return
		}
		if d, c, ok := srv(w, q.Name); ok {
			done(w, setPerson(d, c, q.List, strings.TrimSpace(q.Who), q.Add))
		}
	}))
	mux.HandleFunc("/api/people/whitelist", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name string
			On   bool
		}
		if !readBody(w, r, &q) {
			return
		}
		if d, c, ok := srv(w, q.Name); ok {
			done(w, setWhitelist(d, c, q.On))
		}
	}))
}
