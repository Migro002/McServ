// mcserv: crea y maneja servidores de Minecraft (Java, vanilla) nativos, sin Docker.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	RAM     string `json:"ram"` // ej. 2G, 512M
	Port    int    `json:"port"`
	Offline bool   `json:"offline"`           // no premium: online-mode=false
	Kind    string `json:"kind,omitempty"`    // "" = vanilla, "paper" (plugins) o "fabric" (mods)
	Version string `json:"version,omitempty"` // vacía en servidores creados antes
	Java    int    `json:"java,omitempty"`    // Java mínimo según Mojang; 0 = deducir de la versión
	// JavaPath vacío = automático
	JavaPath string `json:"javaPath,omitempty"`
}

// ModsDir es la carpeta donde este tipo de servidor carga mods o plugins ("" si no admite).
func (c Config) ModsDir() string {
	switch c.Kind {
	case "paper":
		return "plugins"
	case "fabric":
		return "mods"
	}
	return ""
}

var ramRe = regexp.MustCompile(`^[1-9][0-9]*[MG]$`)

func validRAM(s string) bool { return ramRe.MatchString(s) }

func setProp(props, key, val string) string {
	line := key + "=" + val
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `=.*$`)
	if re.MatchString(props) {
		return re.ReplaceAllLiteralString(props, line)
	}
	return props + line + "\n"
}

func setPort(props string, port int) string { return setProp(props, "server-port", strconv.Itoa(port)) }

func die(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func root() string { return filepath.Join(dataHome(), "mcserv") }

// validName evita salir de la carpeta de datos y los nombres que el sistema no admite.
func validName(n string) bool { return n != "" && !strings.ContainsAny(n, "/\\.") && osValidName(n) }

func dir(name string) string {
	if !validName(name) {
		die(fmt.Errorf("nombre inválido: %q", name))
	}
	return filepath.Join(root(), name)
}

func tryCfg(d string) (c Config, err error) {
	b, err := os.ReadFile(filepath.Join(d, "mcserv.json"))
	if err != nil {
		return c, fmt.Errorf("el servidor no existe (%v)", err)
	}
	return c, json.Unmarshal(b, &c)
}

func loadCfg(d string) Config {
	c, err := tryCfg(d)
	if err != nil {
		die(err)
	}
	return c
}

func checkCfg(c Config) error {
	if !validRAM(c.RAM) {
		return fmt.Errorf("ram inválida %q (usa por ejemplo 512M o 2G)", c.RAM)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("puerto inválido: %d", c.Port)
	}
	if c.Kind != "" && c.Kind != "paper" && c.Kind != "fabric" {
		return fmt.Errorf("tipo inválido %q (vanilla, paper o fabric)", c.Kind)
	}
	return nil
}

func writeCfg(d string, c Config) error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return writeAtomic(filepath.Join(d, "mcserv.json"), b, 0o644)
}

func saveCfg(d string, c Config) {
	if err := checkCfg(c); err != nil {
		die(err)
	}
	if err := writeCfg(d, c); err != nil {
		die(err)
	}
	propsPath := filepath.Join(d, "server.properties")
	props, _ := os.ReadFile(propsPath) // si no existe, el servidor lo completa en el primer arranque
	if err := writeAtomic(propsPath, []byte(setProp(setPort(string(props), c.Port), "online-mode", strconv.FormatBool(!c.Offline))), 0o644); err != nil {
		die(err)
	}
}

// writeAtomic: un corte a mitad de escritura no deja el archivo vacío.
func writeAtomic(path string, b []byte, mode os.FileMode) error {
	if err := os.WriteFile(path+".tmp", b, mode); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

const manifestURL = "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json"

type manifest struct {
	Latest   struct{ Release string }
	Versions []struct{ ID, Type, URL string }
}

const userAgent = "mcserv/" + appVersion + " (local Minecraft server manager)"

// appVersion es el único sitio donde se cambia la versión: sale en el panel, en `mcserv version`
// y, con publicar.sh, en los nombres de los archivos. Es la misma que la etiqueta de GitHub.
const appVersion = "v0.2.0-beta.2"

// Paper exige un User-Agent que identifique a la aplicación.
func httpGet(ctx context.Context, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	return http.DefaultClient.Do(req)
}

func getJSON(ctx context.Context, u string, v any) error {
	r, err := httpGet(ctx, u)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("%s: %s", u, r.Status)
	}
	return json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(v)
}

func fetchJSON(u string, v any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // sin esto una red colgada deja la lista de versiones esperando para siempre
	defer cancel()
	return getJSON(ctx, u, v)
}

// releaseIDs: versiones estables, de la más nueva a 1.2.5 (la más vieja con server.jar oficial).
func releaseIDs(m manifest) []string {
	ids := []string{}
	for _, v := range m.Versions {
		if v.Type == "release" {
			ids = append(ids, v.ID)
			if v.ID == "1.2.5" {
				break
			}
		}
	}
	return ids
}

var (
	paperAPI   = "https://fill.papermc.io/v3/projects/paper/versions/"
	fabricMeta = "https://meta.fabricmc.net/v2"
)

func vanillaURL(version string, m manifest) (string, error) {
	for _, v := range m.Versions {
		if v.ID != version {
			continue
		}
		var meta struct {
			Downloads struct{ Server struct{ URL string } }
		}
		if err := fetchJSON(v.URL, &meta); err != nil {
			return "", err
		}
		if meta.Downloads.Server.URL == "" {
			return "", fmt.Errorf("la versión %s no tiene server.jar", version)
		}
		return meta.Downloads.Server.URL, nil
	}
	return "", fmt.Errorf("versión %q no encontrada", version)
}

func paperURL(version string) (string, error) {
	var builds []struct {
		Channel   string
		Downloads map[string]struct{ URL string }
	}
	if err := fetchJSON(paperAPI+url.PathEscape(version)+"/builds", &builds); err != nil {
		return "", fmt.Errorf("Paper no tiene la versión %s (%v)", version, err)
	}
	for _, b := range builds {
		if u := b.Downloads["server:default"].URL; b.Channel == "STABLE" && u != "" {
			return u, nil
		}
	}
	return "", fmt.Errorf("Paper aún no tiene una build estable para %s; prueba con otra versión", version)
}

func fabricURL(version string) (string, error) {
	var loaders []struct {
		Loader struct {
			Version string
			Stable  bool
		}
	}
	var installers []struct {
		Version string
		Stable  bool
	}
	if err := fetchJSON(fabricMeta+"/versions/loader/"+url.PathEscape(version), &loaders); err != nil || len(loaders) == 0 {
		return "", fmt.Errorf("Fabric no soporta la versión %s", version)
	}
	if err := fetchJSON(fabricMeta+"/versions/installer", &installers); err != nil || len(installers) == 0 {
		return "", fmt.Errorf("no pude consultar las versiones del instalador de Fabric")
	}
	loader, installer := loaders[0].Loader.Version, installers[0].Version
	for _, l := range loaders {
		if l.Loader.Stable {
			loader = l.Loader.Version
			break
		}
	}
	for _, i := range installers {
		if i.Stable {
			installer = i.Version
			break
		}
	}
	return fmt.Sprintf("%s/versions/loader/%s/%s/%s/server/jar", fabricMeta, url.PathEscape(version), loader, installer), nil
}

func fetchFile(u, dest string) error {
	r, err := httpGet(context.Background(), u) // la descarga del jar puede tardar: sin límite total
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("%s: %s", u, r.Status)
	}
	if err := writeFile(dest+".part", r.Body); err != nil {
		os.Remove(dest + ".part")
		return err
	}
	return os.Rename(dest+".part", dest) // nunca queda un jar a medias
}

// download deja en dest el jar que se ejecuta con `java -jar` (vanilla, Paper o el lanzador de Fabric).
func download(kind, version, dest string) (string, int, error) {
	var m manifest
	if err := fetchJSON(manifestURL, &m); err != nil {
		return "", 0, err
	}
	if version == "" || version == "latest" {
		version = m.Latest.Release
	}
	var u string
	var err error
	switch kind {
	case "paper":
		u, err = paperURL(version)
	case "fabric":
		u, err = fabricURL(version)
	default:
		u, err = vanillaURL(version, m)
	}
	if err != nil {
		return "", 0, err
	}
	return version, mojangJava(m, version), fetchFile(u, dest)
}

// mojangJava: si no responde, 0 y se deduce de la versión al arrancar.
func mojangJava(m manifest, version string) int {
	for _, v := range m.Versions {
		if v.ID == version {
			var meta struct{ JavaVersion struct{ MajorVersion int } }
			fetchJSON(v.URL, &meta)
			return meta.JavaVersion.MajorVersion
		}
	}
	return 0
}

func pidOf(d string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(d, "mcserv.pid"))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return pid, alive(d, pid)
}

func usage() {
	fmt.Fprint(os.Stderr, `uso:
  mcserv create <nombre> [-kind vanilla|paper|fabric] [-version latest] [-ram 2G] [-port 25565] [-offline] -eula
  mcserv set    <nombre> [-ram 4G] [-port 25566] [-offline=true|false]
  mcserv start  <nombre>
  mcserv stop   <nombre>
  mcserv import <nombre> <carpeta-del-mundo | archivo.zip>
  mcserv export <nombre> <destino.zip> [-data] [-logs] [-secrets]
  mcserv import-server <nombre> <exportación.zip> [-version 1.21.4] -eula
  mcserv list
  mcserv version
  mcserv ui     # interfaz gráfica en http://127.0.0.1:7878 (es lo que hace mcserv sin argumentos)
`)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 { // doble clic en el ejecutable o en el icono: abre la interfaz
		ui()
		return
	}
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == hostCmd {
		host(args)
		return
	}
	switch cmd {
	case "list":
		list()
		return
	case "version":
		fmt.Println("mcserv", appVersion)
		return
	case "ui":
		ui()
		return
	}
	if len(args) < 1 {
		usage()
	}
	name, flags := args[0], args[1:]
	d := dir(name)
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	switch cmd {
	case "create":
		kind := fs.String("kind", "vanilla", "vanilla, paper (plugins) o fabric (mods)")
		version := fs.String("version", "latest", "versión de Minecraft")
		ram := fs.String("ram", "2G", "RAM máxima")
		port := fs.Int("port", 25565, "puerto")
		offline := fs.Bool("offline", false, "modo no premium: entra cualquiera, sin cuenta oficial")
		eula := fs.Bool("eula", false, "aceptas el EULA de Mojang (https://aka.ms/MinecraftEULA)")
		fs.Parse(flags)
		if *kind == "vanilla" {
			*kind = ""
		}
		cfg := Config{RAM: *ram, Port: *port, Offline: *offline, Kind: *kind}
		if err := checkCfg(cfg); err != nil {
			die(err)
		}
		if !*eula {
			die(fmt.Errorf("debes aceptar el EULA con -eula"))
		}
		if _, err := os.Stat(d); err == nil {
			die(fmt.Errorf("ya existe %s", d))
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			die(err)
		}
		if err := os.WriteFile(filepath.Join(d, "eula.txt"), []byte("eula=true\n"), 0o644); err != nil {
			die(err)
		}
		unlock, err := lock(d)
		if err != nil {
			die(err)
		}
		defer unlock()
		saveCfg(d, cfg)
		if cfg.Version, cfg.Java, err = download(*kind, *version, filepath.Join(d, "server.jar")); err != nil {
			unlock()        // Windows no borra un archivo abierto
			os.RemoveAll(d) // no dejar un servidor a medias que impida reintentar con el mismo nombre
			die(err)
		}
		saveCfg(d, cfg)
		fmt.Println("servidor creado")
	case "set":
		c := loadCfg(d)
		fs.StringVar(&c.RAM, "ram", c.RAM, "RAM máxima")
		fs.IntVar(&c.Port, "port", c.Port, "puerto")
		fs.BoolVar(&c.Offline, "offline", c.Offline, "modo no premium (-offline=false para volver a premium)")
		fs.Parse(flags)
		saveCfg(d, c)
		if _, up := pidOf(d); up {
			fmt.Println("aviso: reinicia el servidor para aplicar los cambios")
		}
	case "import":
		if len(flags) != 1 {
			usage()
		}
		loadCfg(d) // falla si el servidor no existe
		importWorld(d, flags[0])
	case "export":
		if len(flags) < 1 {
			usage()
		}
		data := fs.Bool("data", false, "solo datos, sin server.jar ni librerías")
		logs := fs.Bool("logs", false, "incluir registros")
		secrets := fs.Bool("secrets", false, "incluir contraseñas, tokens y claves")
		fs.Parse(flags[1:])
		dest, _ := filepath.Abs(expandHome(flags[0]))
		warn, err := exportServer(context.Background(), d, dest, exportOpts{true, true, true, true, *logs, true, !*data, *secrets}, func(int64, int64) {})
		if err != nil {
			die(err)
		}
		fmt.Println(strings.Join(append(warn, "exportado en "+dest), "\n"))
	case "import-server":
		if len(flags) < 1 {
			usage()
		}
		version := fs.String("version", "", "versión si la exportación no la trae")
		eula := fs.Bool("eula", false, "aceptas el EULA de Mojang")
		fs.Parse(flags[1:])
		if !*eula {
			die(fmt.Errorf("debes aceptar el EULA con -eula"))
		}
		notes, err := importServer(name, flags[0], *version)
		if err != nil {
			die(err)
		}
		fmt.Println(strings.Join(append(notes, "servidor importado"), "\n"))
	case "start":
		start(d, loadCfg(d))
	case "stop":
		stop(d)
	default:
		usage()
	}
}

func start(d string, c Config) {
	if _, up := pidOf(d); up {
		die(fmt.Errorf("ya está corriendo"))
	}
	unlock, err := lock(d)
	if err != nil {
		die(err)
	}
	defer unlock()
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(c.Port))
	if err != nil {
		die(fmt.Errorf("el puerto %d está ocupado: apaga lo que lo usa o cámbialo en Ajustes", c.Port))
	}
	ln.Close()
	if _, err := os.Stat(filepath.Join(d, "server.jar")); err != nil {
		die(fmt.Errorf("falta server.jar"))
	}
	java, err := javaFor(d, c)
	if err != nil {
		die(err)
	}
	args, err := log4jArgs(d, c) // antes de rotar latest.out: de ahí puede salir la versión
	if err != nil {
		die(err)
	}
	if err := writeAtomic(filepath.Join(d, "mcserv.javapath"), []byte(java), 0o644); err != nil {
		die(err)
	}
	// un log por arranque (se conserva el anterior) para que no crezca sin límite
	os.Rename(filepath.Join(d, "latest.out"), filepath.Join(d, "previous.out"))
	pid, err := launch(d, c, java, args)
	if err != nil {
		die(err)
	}
	fmt.Printf("arrancado (pid %d, ram %s, puerto %d). log: %s\n", pid, c.RAM, c.Port, filepath.Join(d, "latest.out"))
}

// sendCmd escribe un comando en la consola del servidor.
func sendCmd(d, line string) error {
	line = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(line))
	if line == "" {
		return fmt.Errorf("comando vacío")
	}
	if _, up := pidOf(d); !up {
		return fmt.Errorf("el servidor está apagado")
	}
	return writeConsole(d, line)
}

func stop(d string) {
	pid, up := pidOf(d)
	if !up {
		die(fmt.Errorf("no está corriendo"))
	}
	unlock, err := lock(d)
	if err != nil {
		die(err)
	}
	defer unlock()
	if err := requestStop(d, pid); err != nil { // el servidor guarda el mundo antes de salir
		die(err)
	}
	for i := 0; i < 60; i++ {
		time.Sleep(time.Second)
		if _, up := pidOf(d); !up {
			os.Remove(filepath.Join(d, "mcserv.pid"))
			fmt.Println("detenido")
			return
		}
	}
	die(fmt.Errorf("sigue vivo tras 60s (pid %d)", pid))
}

type row struct {
	Name  string `json:"name"`
	State string `json:"state"`
	RAM   string `json:"ram"`
	Port  int    `json:"port"`
	Off   bool   `json:"offline"`
	Kind  string `json:"kind"`
	Ver   string `json:"version"`
	RSS   int64  `json:"rss"`
	CPU   int    `json:"cpu"`
}

func listRows() []row {
	rows := []row{}
	ents, _ := os.ReadDir(root())
	for _, e := range ents {
		if !validName(e.Name()) { // carpetas ocultas de una importación en curso
			continue
		}
		d := filepath.Join(root(), e.Name())
		c, err := tryCfg(d)
		if err != nil {
			continue
		}
		state, rss, cpu := status(d)
		rows = append(rows, row{e.Name(), state, c.RAM, c.Port, c.Offline, c.Kind, c.Version, rss, int(cpu + .5)})
	}
	return rows
}

func list() {
	for _, r := range listRows() {
		fmt.Printf("%-16s %-10s ram=%-5s puerto=%d\n", r.Name, r.State, r.RAM, r.Port)
	}
}
