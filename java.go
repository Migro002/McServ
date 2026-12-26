package main

// Detectar, elegir e instalar Java. Lo del sistema solo se lee: mcserv instala y borra
// únicamente dentro de su propia carpeta .java (el punto impide que choque con un servidor).

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type javaRT struct {
	Path    string `json:"path"`
	Major   int    `json:"major"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
	Managed bool   `json:"managed"`
	Release string `json:"release,omitempty"`
}

var (
	adoptiumAPI = "https://api.adoptium.net/v3"
	javaLinkOK  = func(u *url.URL) bool { return u.Scheme == "https" && u.Host == "github.com" } // ahí publica Temurin
	verRe       = regexp.MustCompile(`(?m)^\s*java\.version = (\S+)`)
	archRe      = regexp.MustCompile(`(?m)^\s*os\.arch = (\S+)`)
	probed      sync.Map // ruta+fecha -> javaRT, para no relanzar java en cada consulta
)

func javaRoot() string { return filepath.Join(root(), ".java") }

func javaExe(home string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "bin", "java.exe")
	}
	return filepath.Join(home, "bin", "java")
}

func majorOf(v string) int {
	p := strings.FieldsFunc(v, func(r rune) bool { return r < '0' || r > '9' })
	if len(p) == 0 {
		return 0
	}
	if p[0] == "1" && len(p) > 1 { // 1.8.0_x es Java 8
		p = p[1:]
	}
	n, _ := strconv.Atoi(p[0])
	return n
}

// probeJava ejecuta `java -version`: así se sabe además que de verdad funciona.
func probeJava(path string) (j javaRT, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return j, err
	}
	key := fmt.Sprint(path, st.ModTime().UnixNano(), st.Size())
	if v, ok := probed.Load(key); ok {
		return v.(javaRT), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-XshowSettings:properties", "-version")
	hideWindow(cmd)
	out, _ := cmd.CombinedOutput()
	v := verRe.FindSubmatch(out)
	if v == nil {
		return j, fmt.Errorf("%s no se pudo ejecutar como Java", path)
	}
	j = javaRT{Path: path, Version: string(v[1]), Major: majorOf(string(v[1]))}
	if a := archRe.FindSubmatch(out); a != nil {
		j.Arch = string(a[1])
	}
	probed.Store(key, j)
	return j, nil
}

// detectJava devuelve los Java utilizables y cuál es el del PATH (el que se usaba hasta ahora).
func detectJava() (found []javaRT, onPath string) {
	var paths []string
	if p, err := exec.LookPath("java"); err == nil {
		paths = append(paths, p)
		onPath = p
	}
	if h := os.Getenv("JAVA_HOME"); h != "" {
		paths = append(paths, javaExe(h))
	}
	managed, _ := filepath.Glob(filepath.Join(javaRoot(), "temurin-*"))
	for _, pat := range append(javaDirs(), managed...) {
		homes, _ := filepath.Glob(pat)
		for _, h := range homes {
			paths = append(paths, javaExe(h))
		}
	}
	seen := map[string]bool{}
	for _, p := range paths {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			real = p // si no se puede resolver se usa tal cual; probeJava descarta lo que no exista
		}
		if p == onPath {
			onPath = real
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		j, err := probeJava(real)
		if err != nil && real != p { // mise y otros: el lanzador solo hace de Java si se le llama "java"
			if onPath == real {
				onPath = p
			}
			real = p
			j, err = probeJava(p)
		}
		if err != nil {
			continue
		}
		if base, e := filepath.EvalSymlinks(javaRoot()); e == nil && strings.HasPrefix(real, base+string(os.PathSeparator)) {
			j.Managed = true
			b, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(real)), "mcserv-release.txt"))
			j.Release = strings.TrimSpace(string(b))
		}
		found = append(found, j)
	}
	sort.SliceStable(found, func(a, b int) bool { return found[a].Major > found[b].Major })
	return found, onPath
}

// requiredJava es el mínimo por versión de Minecraft, para servidores sin el dato de Mojang. 0 = no se sabe.
func requiredJava(v string) int {
	var a, b, c int
	n, _ := fmt.Sscanf(v, "%d.%d.%d", &a, &b, &c)
	switch {
	case n == 0 || a != 1 && a < 26:
		return 0
	case a >= 26:
		return 25
	case b > 20 || b == 20 && c >= 5:
		return 21
	case b >= 17:
		return 17
	}
	return 8
}

func (j javaRT) is32() bool { return j.Arch == "x86" || j.Arch == "i386" || j.Arch == "arm" }

func requiredFor(d string, c Config) int {
	if c.Java > 0 {
		return c.Java
	}
	return requiredJava(mcVersion(d, c))
}

// pickJava elige el ejecutable. Si el del PATH sirve se sigue usando, como siempre.
func pickJava(need int, pinned string, found []javaRT, onPath string) (string, error) {
	var exact, inPath, lowest string
	low := 0
	for _, j := range found {
		if j.Path == pinned && pinned != "" {
			if j.Major < need {
				return "", fmt.Errorf("el Java %d elegido es demasiado antiguo: este servidor necesita Java %d", j.Major, need)
			}
			return pinned, nil
		}
		// uno de 32 bits no puede reservar la RAM habitual: cede ante uno de 64 que sirva igual
		if j.is32() && slices.ContainsFunc(found, func(k javaRT) bool {
			return !k.is32() && k.Major >= need && (need >= 17 || k.Major == j.Major)
		}) {
			continue
		}
		if j.Major == need && exact == "" {
			exact = j.Path
		}
		if j.Major >= need {
			if j.Path == onPath {
				inPath = j.Path
			}
			if low == 0 || j.Major < low {
				lowest, low = j.Path, j.Major
			}
		}
	}
	switch {
	case pinned != "":
		// solo se ejecutan rutas detectadas: un mcserv.json importado no puede señalar cualquier programa
		return "", fmt.Errorf("el Java elegido para este servidor ya no está: elige otro en Ajustes")
	case need == 0 && onPath != "":
		return onPath, nil
	case need > 0 && need < 17 && exact != "": // las versiones viejas son las que fallan con Java nuevo
		return exact, nil
	case inPath != "":
		return inPath, nil
	case exact != "":
		return exact, nil
	case lowest != "":
		return lowest, nil
	case need == 0:
		return "", fmt.Errorf("no encontré Java: instálalo en la sección Java de mcserv")
	}
	return "", fmt.Errorf("este servidor necesita Java %d o superior: instálalo en la sección Java de mcserv", need)
}

func javaFor(d string, c Config) (string, error) {
	found, onPath := detectJava()
	return pickJava(requiredFor(d, c), c.JavaPath, found, onPath)
}

type temurin struct {
	Release string `json:"release_name"`
	Binary  struct {
		Package struct {
			Name, Link, Checksum string
			Size                 int64
		}
	}
}

func latestTemurin(ctx context.Context, major int) (t temurin, err error) {
	arch, ok := map[string]string{"amd64": "x64", "arm64": "aarch64"}[runtime.GOARCH]
	if !ok {
		return t, fmt.Errorf("no hay descarga automática para %s: instala Java a mano", runtime.GOARCH)
	}
	u := fmt.Sprintf("%s/assets/latest/%d/hotspot?architecture=%s&image_type=jre&os=%s&vendor=eclipse", adoptiumAPI, major, arch, runtime.GOOS)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var list []temurin
	if err := getJSON(ctx, u, &list); err != nil {
		return t, fmt.Errorf("no pude consultar Adoptium: %w", err)
	}
	if len(list) == 0 {
		return t, fmt.Errorf("Adoptium no publica Java %d para este sistema", major)
	}
	t = list[0]
	p := t.Binary.Package
	link, err := url.Parse(p.Link)
	if err != nil || !javaLinkOK(link) || len(p.Checksum) != 64 || p.Name != filepath.Base(p.Name) {
		return t, fmt.Errorf("Adoptium devolvió una descarga que no puedo verificar")
	}
	return t, nil
}

type counter struct {
	n        int64
	total    int64
	progress func(done, total int64)
}

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	c.progress(c.n, c.total)
	return len(p), nil
}

// downloadVerified baja u a dest, reanudando lo que quedó, y solo lo acepta si coincide el SHA-256 (o SHA-512, según lo largo que sea sum).
func downloadVerified(ctx context.Context, u, dest, sum string, size int64, progress func(done, total int64)) error {
	part := dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	have, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if size <= 0 || have < size {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", userAgent)
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer r.Body.Close()
		if r.StatusCode == http.StatusOK { // el servidor no reanuda: desde cero
			have = 0
			if err := f.Truncate(0); err != nil {
				return err
			}
			f.Seek(0, io.SeekStart)
		} else if r.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("la descarga falló: %s", r.Status)
		}
		if _, err := io.Copy(io.MultiWriter(f, &counter{have, size, progress}), r.Body); err != nil {
			return err // el .part se conserva para reanudar
		}
	}
	f.Seek(0, io.SeekStart)
	h := sha256.New()
	if len(sum) == 2*sha512.Size {
		h = sha512.New()
	}
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	f.Close()
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), sum) {
		os.Remove(part)
		return fmt.Errorf("el archivo descargado no coincide con la huella publicada: se descartó")
	}
	return os.Rename(part, dest)
}

// untar extrae un .tar.gz sin salirse de dst. Los enlaces se crean al final para que nada se escriba a través de ellos.
func untar(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	links := map[string]string{}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(h.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("archivo con ruta peligrosa: %q", h.Name)
		}
		p := filepath.Join(dst, name)
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
				var out *os.File
				if out, err = os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o755|0o600); err == nil {
					_, err = io.Copy(out, r)
					if e := out.Close(); err == nil {
						err = e
					}
				}
			}
		case tar.TypeSymlink:
			// en Windows "/etc" no cuenta como absoluta, de ahí la segunda comprobación
			if filepath.IsAbs(h.Linkname) || strings.HasPrefix(h.Linkname, "/") || !filepath.IsLocal(filepath.Join(filepath.Dir(name), h.Linkname)) {
				return fmt.Errorf("enlace peligroso: %q", h.Name)
			}
			links[p] = h.Linkname
		}
		if err != nil {
			return err
		}
	}
	for p, target := range links {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.Symlink(target, p); err != nil {
			return err
		}
	}
	return nil
}

// installJava instala o actualiza el JRE de Temurin. El anterior solo se quita si el nuevo funciona.
func installJava(ctx context.Context, major int, progress func(done, total int64)) error {
	t, err := latestTemurin(ctx, major)
	if err != nil {
		return err
	}
	p := t.Binary.Package
	dl := filepath.Join(javaRoot(), ".dl")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		return err
	}
	arc := filepath.Join(dl, p.Name)
	if err := downloadVerified(ctx, p.Link, arc, p.Checksum, p.Size, progress); err != nil {
		return err
	}
	defer os.Remove(arc)
	tmp, err := os.MkdirTemp(javaRoot(), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if strings.HasSuffix(p.Name, ".zip") {
		err = unzip(arc, tmp)
	} else {
		err = untar(arc, tmp)
	}
	if err != nil {
		return err
	}
	homes, _ := filepath.Glob(filepath.Join(tmp, "*"))
	if len(homes) != 1 {
		return fmt.Errorf("el paquete de Java no tiene la forma esperada")
	}
	j, err := probeJava(javaExe(homes[0]))
	if err != nil || j.Major != major {
		return fmt.Errorf("el Java descargado no funciona en este equipo (%v)", err)
	}
	if err := os.WriteFile(filepath.Join(homes[0], "mcserv-release.txt"), []byte(t.Release), 0o644); err != nil {
		return err
	}
	dst := filepath.Join(javaRoot(), "temurin-"+strconv.Itoa(major))
	old := dst + ".old"
	os.RemoveAll(old)
	if _, err := os.Stat(dst); err == nil {
		if javaInUse(dst) {
			return fmt.Errorf("apaga los servidores que usan Java %d antes de actualizarlo", major)
		}
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	if err := os.Rename(homes[0], dst); err != nil {
		os.Rename(old, dst)
		return err
	}
	return os.RemoveAll(old)
}

// javaInUse: start deja en mcserv.javapath con qué Java arrancó cada servidor.
func javaInUse(dir string) bool {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for _, n := range serverNames() {
		d := filepath.Join(root(), n)
		b, _ := os.ReadFile(filepath.Join(d, "mcserv.javapath"))
		if _, up := pidOf(d); up && strings.HasPrefix(string(b), dir+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// removeJava solo borra Java instalados por mcserv y que ningún servidor esté usando o tenga elegido.
func removeJava(major int) error {
	dst := filepath.Join(javaRoot(), "temurin-"+strconv.Itoa(major))
	real, err := filepath.EvalSymlinks(dst)
	if err != nil {
		return fmt.Errorf("mcserv no ha instalado Java %d", major)
	}
	if javaInUse(dst) {
		return fmt.Errorf("apaga los servidores que usan Java %d", major)
	}
	for _, n := range serverNames() {
		if c, err := tryCfg(filepath.Join(root(), n)); err == nil && strings.HasPrefix(c.JavaPath, real+string(os.PathSeparator)) {
			return fmt.Errorf("%s tiene elegido este Java: cámbialo en sus Ajustes", n)
		}
	}
	return os.RemoveAll(dst)
}
