package main

// Bedrock Dedicated Server: el servidor oficial para móvil, consola y Windows. No usa Java, va por UDP y
// tiene sus propias opciones, listas de jugadores y formato de mundo.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const bedrock = "bedrock"

var bedrockLinks = "https://net-secondary.web.minecraft-services.net/api/v1.0/download/links"

var (
	bedrockZipRe = regexp.MustCompile(`^bedrock-server-([0-9.]+)\.zip$`)
	bedrockVerRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+){2,4}$`)
	gamertagRe   = regexp.MustCompile(`^\.?[\p{L}\p{N}_ -]{1,32}$`) // pueden llevar espacios; con Floodgate empiezan por un punto
	xuidRe       = regexp.MustCompile(`^\d{5,20}$`)
	bedJoinRe    = regexp.MustCompile(`^Player (dis)?connected: (.+?), xuid: ?(\d*)`)
)

var bedrockCatalog = []setting{
	{Key: "difficulty", Group: "Partida", Label: "Dificultad", Type: "select", Default: "easy", Options: [][2]string{{"peaceful", "Pacífico"}, {"easy", "Fácil"}, {"normal", "Normal"}, {"hard", "Difícil"}}},
	{Key: "gamemode", Group: "Partida", Label: "Modo de juego", Type: "select", Default: "survival", Help: "Para jugadores nuevos: quien ya entró conserva el suyo.", Options: [][2]string{{"survival", "Supervivencia"}, {"creative", "Creativo"}, {"adventure", "Aventura"}}},
	{Key: "allow-cheats", Group: "Partida", Label: "Permitir trucos (comandos)", Type: "bool", Default: "false"},
	{Key: "default-player-permission-level", Group: "Partida", Label: "Permiso de los jugadores nuevos", Type: "select", Default: "member", Options: [][2]string{{"visitor", "Visitante (solo mira)"}, {"member", "Miembro"}, {"operator", "Operador (todo)"}}},

	{Key: "level-seed", Group: "Mundo", Label: "Semilla", Type: "text", Help: "Vacía: al azar.", world: always},

	{Key: "server-name", Group: "Servidor", Label: "Nombre en la lista de servidores", Type: "text", Default: "Dedicated Server"},
	{Key: "server-public-ip", Group: "Servidor", Label: "IP pública", Type: "text", Help: "Solo si entran desde internet abriendo puertos en el router. En la misma red o con Tailscale, vacía."},
	{Key: "enable-lan-visibility", Group: "Servidor", Label: "Mostrarse automáticamente a los equipos de la misma red", Type: "bool", Default: "true"},
	{Key: "max-players", Group: "Servidor", Label: "Máximo de jugadores", Type: "int", Default: "10", Min: 1, Max: 10000},
	{Key: "player-idle-timeout", Group: "Servidor", Label: "Expulsar por inactividad (minutos)", Type: "int", Default: "30", Max: 10000, Help: "0: nunca."},
	{Key: "texturepack-required", Group: "Servidor", Label: "Obligar a usar los paquetes de textura del mundo", Type: "bool", Default: "false"},

	{Key: "view-distance", Group: "Rendimiento", Label: "Distancia de visión (chunks)", Type: "int", Default: "32", Min: 5, Max: 96, Help: "Menos gasta menos RAM y CPU."},
	{Key: "tick-distance", Group: "Rendimiento", Label: "Distancia de simulación (chunks)", Type: "int", Default: "4", Min: 4, Max: 12, Help: "Hasta dónde se mueven animales, cultivos y máquinas."},
	{Key: "max-threads", Group: "Rendimiento", Label: "Máximo de hilos", Type: "int", Default: "8", Max: 256, Help: "0: los que quiera."},
}

func bedrockExe() string {
	if runtime.GOOS == "windows" {
		return "bedrock_server.exe"
	}
	return "bedrock_server"
}

// bedrockProps pone en server.properties lo que depende de los ajustes de mcserv.
func bedrockProps(props string, c Config) string {
	if c.Offline { // con las dos cosas a la vez, Bedrock se niega a arrancar
		props = setProp(props, "allow-list", "false")
	}
	return props
}

// bedrockURL da el enlace oficial de la versión pedida o de la última.
func bedrockURL(version string) (link, ver string, err error) {
	kind := map[string]string{"linux": "serverBedrockLinux", "windows": "serverBedrockWindows"}[runtime.GOOS]
	if kind == "" || runtime.GOARCH != "amd64" {
		return "", "", errors.New("Mojang solo publica el servidor Bedrock para Linux y Windows de 64 bits (x86)")
	}
	var r struct {
		Result struct {
			Links []struct{ DownloadType, DownloadURL string }
		}
	}
	if err := fetchJSON(bedrockLinks, &r); err != nil {
		return "", "", fmt.Errorf("no pude consultar la última versión de Bedrock: %w", err)
	}
	for _, l := range r.Result.Links {
		u, err := url.Parse(l.DownloadURL)
		if l.DownloadType != kind || err != nil || u.Scheme != "https" || u.Host != "www.minecraft.net" {
			continue
		}
		if m := bedrockZipRe.FindStringSubmatch(path.Base(u.Path)); m != nil {
			if version == "" || version == "latest" || version == m[1] {
				return l.DownloadURL, m[1], nil
			}
			if !bedrockVerRe.MatchString(version) {
				return "", "", fmt.Errorf("%q no es una versión de Bedrock (por ejemplo %s)", version, m[1])
			}
			return strings.Replace(l.DownloadURL, m[1], version, 1), version, nil
		}
	}
	return "", "", errors.New("Mojang no anuncia ahora mismo una descarga de Bedrock que mcserv reconozca")
}

// bedrockKeep: lo que es del usuario y no se pisa al actualizar o al importar sobre lo que ya hay.
var bedrockKeep = []string{"server.properties", "allowlist.json", "permissions.json", "config"}

func installBedrock(dir string, c *Config, version string) error {
	link, ver, err := bedrockURL(version)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, modStage)
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	zip, x := filepath.Join(tmp, "s.zip"), filepath.Join(tmp, "x")
	if err := fetchFile(link, zip); err != nil {
		return err
	}
	if err := unzip(zip, x); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(x, bedrockExe())); err != nil {
		return errors.New("la descarga de Bedrock no trae el servidor")
	}
	ents, err := os.ReadDir(x)
	if err != nil {
		return err
	}
	for _, e := range ents {
		from, to := filepath.Join(x, e.Name()), filepath.Join(dir, e.Name())
		if _, err := os.Stat(to); err == nil && slices.Contains(bedrockKeep, e.Name()) {
			continue
		}
		if e.IsDir() { // se mezcla: ahí van también los paquetes que añada el usuario
			err = copyTree(from, to)
		} else {
			os.Remove(to) // Linux no deja escribir encima de un programa, pero sí sustituirlo
			err = os.Rename(from, to)
		}
		if err != nil {
			return err
		}
	}
	c.Version, c.Java, c.Loader = ver, 0, ""
	pp := filepath.Join(dir, "server.properties")
	b, _ := os.ReadFile(pp)
	if !worldExists(dir, *c) {
		b = []byte(setProp(string(b), "level-name", "world"))
	}
	return writeAtomic(pp, b, 0o644)
}

// updateBedrock pone la última versión. Las apps se actualizan solas y no entran en un servidor más viejo.
func updateBedrock(d string) (string, error) {
	unlock, err := lock(d)
	if err != nil {
		return "", err
	}
	defer unlock()
	c, err := tryCfg(d)
	if err != nil {
		return "", err
	}
	if c.Kind != bedrock {
		return "", errors.New("solo se actualizan así los servidores Bedrock")
	}
	if _, up := pidOf(d); up {
		return "", errors.New("apaga el servidor antes de actualizarlo")
	}
	_, ver, err := bedrockURL("")
	if err != nil {
		return "", err
	}
	if _, e := runArgs(d, c); e == nil && ver == c.Version {
		return "ya tienes la última versión (" + ver + ")", nil
	}
	note := ""
	if worldExists(d, c) { // al abrirlo, la versión nueva convierte el mundo y no hay vuelta atrás
		bak := worldPath(d, c) + ".bak-" + time.Now().Format("20060102-150405")
		if err := copyTree(worldPath(d, c), bak); err != nil {
			os.RemoveAll(bak)
			return "", err
		}
		note = "; copia del mundo en " + bak
	}
	if err := installBedrock(d, &c, ver); err != nil {
		return "", err
	}
	return "actualizado a " + ver + note, writeCfg(d, c)
}

func worldPath(d string, c Config) string {
	if c.Kind == bedrock {
		return filepath.Join(d, "worlds", levelName(d))
	}
	return filepath.Join(d, levelName(d))
}

// prepareBedrock deja listo el arranque: puerto libre (en TCP y en UDP), identidad, permisos y librerías.
func prepareBedrock(d string, c Config) (exe string, err error) {
	if !portFree(c.Port) {
		return "", fmt.Errorf("el puerto %d está ocupado: apaga lo que lo usa o cámbialo en Ajustes", c.Port)
	}
	if err := bedrockIdentity(d); err != nil {
		return "", err
	}
	exe = filepath.Join(d, bedrockExe())
	if err := os.Chmod(exe, 0o755); err != nil { // un .zip no guarda el permiso de ejecución
		return "", err
	}
	return exe, os.Setenv("LD_LIBRARY_PATH", d) // lo pide Mojang en Linux; en Windows no hace nada
}

// bedrockIdentity crea la clave del servidor. Sin ella estrena identidad en cada arranque y los jugadores
// tienen que volver a aceptarlo.
func bedrockIdentity(d string) error {
	p := filepath.Join(d, "keys", "server_identity_key.pem")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return err
	}
	b, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return writeAtomic(p, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: b}), 0o600)
}

func bedrockEvent(msg string) (ev, bool) {
	m := bedJoinRe.FindStringSubmatch(msg)
	if m == nil {
		return ev{}, false
	}
	return ev{map[bool]string{true: "leave", false: "join"}[m[1] != ""], m[2], m[3]}, true
}

// bedrockPeople: Bedrock no tiene bloqueos, y guarda los operadores por xuid, el número de su cuenta Xbox.
func bedrockPeople(d string, c Config) map[string]any {
	_, ps := readProps(d, c)
	out := map[string]any{"on": propValue(ps, "allow-list", "false") == "true", "offline": c.Offline, "legacy": false, "banned": []string{}, "ips": []string{}}
	allow, ops := []string{}, []string{}
	es, err := readPeople(d, "allowlist.json")
	for _, e := range es {
		if n := who(e); n != "" {
			allow = append(allow, n)
		}
	}
	perms, err2 := readPeople(d, "permissions.json")
	if err = errors.Join(err, err2); err != nil {
		out["error"] = err.Error()
	}
	names := bedrockNames(d)
	for _, e := range perms {
		if x, _ := e["xuid"].(string); e["permission"] == "operator" && x != "" {
			n := x
			if names[x] != "" {
				n = names[x]
			}
			ops = append(ops, n)
		}
	}
	slices.Sort(allow)
	slices.Sort(ops)
	out["whitelist"], out["ops"] = allow, ops
	return out
}

// bedrockNames relaciona el xuid de quien ya entró con su nombre.
func bedrockNames(d string) map[string]string {
	playersMu.Lock()
	defer playersMu.Unlock()
	m := map[string]string{}
	for n, p := range loadPlayers(d) {
		if xuidRe.MatchString(p.UUID) {
			m[p.UUID] = n
		}
	}
	return m
}

// setBedrockPerson cambia el archivo y, si está encendido, le pide que lo vuelva a leer.
func setBedrockPerson(d string, c Config, list, name string, add bool) error {
	if !gamertagRe.MatchString(name) {
		return fmt.Errorf("%q no es un nombre de jugador válido", name)
	}
	up, unlock, err := quiet(d)
	if err != nil {
		return err
	}
	defer unlock()
	var file, reload string
	var same func(map[string]any) bool
	var e map[string]any
	switch list {
	case "whitelist":
		file, reload = "allowlist.json", "allowlist reload"
		same = func(e map[string]any) bool { return strings.EqualFold(who(e), name) }
		e = map[string]any{"ignoresPlayerLimit": false, "name": name}
	case "ops":
		file, reload = "permissions.json", "permission reload"
		if add && c.Offline {
			return errors.New("en modo no premium Bedrock no guarda operadores: con el jugador dentro, escribe op y su nombre en la consola")
		}
		xuid := ""
		if xuidRe.MatchString(name) {
			xuid = name
		}
		for x, n := range bedrockNames(d) {
			if strings.EqualFold(n, name) {
				xuid = x
			}
		}
		if xuid == "" {
			return fmt.Errorf("%s tiene que entrar antes una vez, con su cuenta y con mcserv abierto: Bedrock reconoce a los operadores por ella", name)
		}
		same = func(e map[string]any) bool { return e["xuid"] == xuid }
		e = map[string]any{"permission": "operator", "xuid": xuid}
	default:
		return errors.New("Bedrock no tiene lista de bloqueados: activa la lista de permitidos")
	}
	es, err := readPeople(d, file)
	if err != nil {
		return err // no pisar un archivo que no se entiende
	}
	es = slices.DeleteFunc(es, same)
	if add {
		es = append(es, e)
	}
	if es == nil {
		es = []map[string]any{}
	}
	b, _ := json.MarshalIndent(es, "", "  ")
	if err := writeAtomic(filepath.Join(d, file), b, 0o644); err != nil || !up {
		return err
	}
	return sendCmd(d, reload)
}

func setAllowlist(d string, c Config, on bool) error {
	if on && c.Offline {
		return errors.New("Bedrock no admite la lista de permitidos en modo no premium: quítalo antes en Ajustes")
	}
	up, unlock, err := quiet(d)
	if err != nil {
		return err
	}
	defer unlock()
	props, _ := readProps(d, c)
	if err := writeAtomic(filepath.Join(d, "server.properties"), []byte(setProp(string(props), "allow-list", strconv.FormatBool(on))), 0o644); err != nil || !up {
		return err
	}
	return sendCmd(d, "allowlist "+map[bool]string{true: "on", false: "off"}[on])
}

// bedrockOnline cuenta a los jugadores por la consola: Bedrock no tiene una consulta de estado como la de Java.
func bedrockOnline(d string) (n int) {
	playersMu.Lock()
	defer playersMu.Unlock()
	for _, p := range loadPlayers(d) {
		if p.Online {
			n++
		}
	}
	return
}
