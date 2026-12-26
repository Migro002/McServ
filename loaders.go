package main

// Tipos de servidor y cómo se instala y se arranca cada uno. Forge, NeoForge y Quilt no dan un jar listo:
// hay que ejecutar su instalador oficial, que descarga las librerías y prepara la carpeta.

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type kindInfo struct {
	dir     string   // donde carga mods o plugins
	loaders []string // qué le sirve de Modrinth
	dep     string   // su nombre en un .mrpack ("" = no hay modpacks)
}

// "" es vanilla.
// Las que no tienen carpeta no cargan mods ni plugins.
var kinds = map[string]kindInfo{
	"":         {},
	"paper":    {"plugins", []string{"paper", "spigot", "bukkit"}, ""},
	"purpur":   {"plugins", []string{"purpur", "paper", "spigot", "bukkit"}, ""},
	"fabric":   {"mods", []string{"fabric"}, "fabric-loader"},
	"quilt":    {"mods", []string{"quilt", "fabric"}, "quilt-loader"}, // Quilt carga también los mods de Fabric
	"forge":    {"mods", []string{"forge"}, "forge"},
	"neoforge": {"mods", []string{"neoforge"}, "neoforge"},
	bedrock:    {},
}

var (
	purpurAPI   = "https://api.purpurmc.org/v2/purpur/"
	quiltMeta   = "https://meta.quiltmc.org/v3/versions/"
	forgeMaven  = "https://maven.minecraftforge.net/net/minecraftforge/forge/"
	forgePromos = "https://files.minecraftforge.net/net/minecraftforge/forge/promotions_slim.json"
	neoMaven    = "https://maven.neoforged.net/releases/net/neoforged/neoforge/"
)

const quiltJar = "quilt-server-launch.jar"

var loaderRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,60}$`)

// install deja en dir el servidor de tipo c.Kind y completa c.Version, c.Java y c.Loader. version "" es la última
// y c.Loader "" la recomendada para esa versión.
func install(ctx context.Context, dir string, c *Config, version string) error {
	if c.Kind == bedrock {
		return installBedrock(dir, c, version)
	}
	var m manifest
	if err := fetchJSON(manifestURL, &m); err != nil {
		return err
	}
	if version == "" || version == "latest" {
		version = m.Latest.Release
	}
	c.Version, c.Java = version, mojangJava(m, version)
	var u string
	var err error
	switch c.Kind {
	case "paper":
		u, err = paperURL(version)
	case "purpur":
		u, err = purpurURL(version)
	case "fabric":
		u, err = fabricURL(version, c.Loader)
	case "quilt":
		return installQuilt(ctx, dir, c)
	case "forge", "neoforge":
		return installForge(ctx, dir, c)
	default:
		u, err = vanillaURL(version, m)
	}
	if err != nil {
		return err
	}
	return fetchFile(u, filepath.Join(dir, "server.jar"))
}

func purpurURL(version string) (string, error) {
	u := purpurAPI + url.PathEscape(version)
	var v struct{ Builds struct{ Latest string } }
	if err := fetchJSON(u, &v); err != nil || v.Builds.Latest == "" {
		return "", fmt.Errorf("Purpur no tiene la versión %s", version)
	}
	return u + "/" + url.PathEscape(v.Builds.Latest) + "/download", nil
}

func installQuilt(ctx context.Context, dir string, c *Config) error {
	var loaders []struct{ Loader struct{ Version string } }
	var installers []struct{ URL string }
	if err := fetchJSON(quiltMeta+"loader/"+url.PathEscape(c.Version), &loaders); err != nil || len(loaders) == 0 {
		return fmt.Errorf("Quilt no soporta la versión %s", c.Version)
	}
	if err := fetchJSON(quiltMeta+"installer", &installers); err != nil || len(installers) == 0 {
		return errors.New("no pude consultar las versiones del instalador de Quilt")
	}
	if c.Loader == "" {
		var vs []string
		for _, l := range loaders { // vienen sin ordenar
			vs = append(vs, l.Loader.Version)
		}
		c.Loader = newest(vs)
	}
	with := *c
	with.Java = max(17, requiredFor(dir, *c)) // lo pide el instalador, aunque el servidor use Java 8
	return runInstaller(ctx, dir, with, installers[0].URL, "install", "server", c.Version, c.Loader, "--install-dir="+dir, "--download-server")
}

// mavenVersions lee la lista de versiones publicadas en un repositorio Maven.
func mavenVersions(ctx context.Context, base string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := httpGet(ctx, base+"maven-metadata.xml")
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", base, r.Status)
	}
	var v struct {
		Versions []string `xml:"versioning>versions>version"`
	}
	err = xml.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&v)
	return v.Versions, err
}

// neoPrefix: NeoForge numera sus versiones según Minecraft (1.21.1 → 21.1.x, 1.21 → 21.0.x, 26.1 → 26.1.0.x).
func neoPrefix(mc string) string {
	old := strings.HasPrefix(mc, "1.")
	p := strings.Split(strings.TrimPrefix(mc, "1."), ".")
	for len(p) < 2 || !old && len(p) < 3 {
		p = append(p, "0")
	}
	return strings.Join(p, ".") + "."
}

// newest elige la versión más alta, y una beta solo si no hay otra.
func newest(vs []string) (best string) {
	nums := func(v string) (n []int) {
		v, _, _ = strings.Cut(v, "-")
		for _, s := range strings.Split(v, ".") {
			i, _ := strconv.Atoi(s)
			n = append(n, i)
		}
		return
	}
	for _, v := range vs {
		beta, bestBeta := strings.Contains(v, "-"), strings.Contains(best, "-")
		if best == "" || bestBeta && !beta || beta == bestBeta && slices.Compare(nums(v), nums(best)) >= 0 {
			best = v
		}
	}
	return
}

func installForge(ctx context.Context, dir string, c *Config) error {
	name, base := "Forge", forgeMaven
	if c.Kind == "neoforge" {
		name, base = "NeoForge", neoMaven
	}
	all, err := mavenVersions(ctx, base)
	if err != nil {
		return fmt.Errorf("no pude consultar las versiones de %s: %w", name, err)
	}
	full := ""
	if c.Kind == "neoforge" {
		if c.Loader == "" {
			c.Loader = newest(slices.DeleteFunc(slices.Clone(all), func(v string) bool { return !strings.HasPrefix(v, neoPrefix(c.Version)) }))
		}
		if slices.Contains(all, c.Loader) {
			full = c.Loader
		}
	} else {
		if c.Loader == "" {
			var p struct{ Promos map[string]string }
			if err := fetchJSON(forgePromos, &p); err != nil {
				return fmt.Errorf("no pude consultar las versiones de Forge: %w", err)
			}
			if c.Loader = p.Promos[c.Version+"-recommended"]; c.Loader == "" {
				c.Loader = p.Promos[c.Version+"-latest"]
			}
		}
		want := c.Version + "-" + c.Loader
		if i := slices.IndexFunc(all, func(v string) bool { return v == want || strings.HasPrefix(v, want+"-") }); c.Loader != "" && i >= 0 { // algunas viejas repiten la de Minecraft al final
			full = all[i]
		}
	}
	if full == "" {
		return fmt.Errorf("%s no tiene versión para Minecraft %s", name, c.Version)
	}
	u := base + url.PathEscape(full) + "/" + strings.ToLower(name) + "-" + url.PathEscape(full) + "-installer.jar"
	if err := runInstaller(ctx, dir, *c, u, "--installServer"); err != nil {
		return err
	}
	if _, err := runArgs(dir, *c); err == nil {
		return nil
	}
	// hasta 1.16.5 el instalador deja un forge-….jar que se ejecuta con -jar: con el nombre de siempre todo lo demás ya funciona
	jars, _ := filepath.Glob(filepath.Join(dir, "*forge-*.jar"))
	if len(jars) != 1 {
		return fmt.Errorf("el instalador de %s no dejó un servidor que mcserv sepa arrancar", name)
	}
	return os.Rename(jars[0], filepath.Join(dir, "server.jar"))
}

// runInstaller descarga un instalador oficial y lo ejecuta en dir con el Java que usará el servidor.
func runInstaller(ctx context.Context, dir string, c Config, u string, args ...string) error {
	java, err := javaFor(dir, c)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "mcserv-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	jar := filepath.Join(tmp, "installer.jar")
	if err := fetchFile(u, jar); err != nil {
		return fmt.Errorf("no pude descargar el instalador: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	p := exec.CommandContext(ctx, java, append([]string{"-Djava.awt.headless=true", "-jar", jar}, args...)...)
	p.Dir = dir
	hideWindow(p)
	out, err := p.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if len(out) > 600 {
			out = out[len(out)-600:]
		}
		return fmt.Errorf("falló el instalador (%v): %s", err, strings.ToValidUTF8(strings.TrimSpace(string(out)), ""))
	}
	os.Remove(filepath.Join(dir, "installer.jar.log"))
	return nil
}

// runArgs dice con qué opciones de java se arranca el servidor de d.
func runArgs(d string, c Config) ([]string, error) {
	jar := "server.jar"
	switch c.Kind {
	case "forge", "neoforge": // desde 1.17 se arranca con un archivo de opciones propio de cada sistema
		file := "unix_args.txt"
		if runtime.GOOS == "windows" {
			file = "win_args.txt"
		}
		for _, dir := range []string{"minecraftforge/forge", "neoforged/neoforge"} {
			if m, _ := filepath.Glob(filepath.Join(d, "libraries/net", dir, "*", file)); len(m) > 0 {
				rel, err := filepath.Rel(d, m[len(m)-1])
				return []string{"@" + filepath.ToSlash(rel)}, err
			}
		}
	case "quilt":
		jar = quiltJar
	case bedrock:
		if _, err := os.Stat(filepath.Join(d, bedrockExe())); err != nil {
			return nil, fmt.Errorf("falta %s", bedrockExe())
		}
		return nil, nil
	}
	if _, err := os.Stat(filepath.Join(d, jar)); err != nil {
		return nil, fmt.Errorf("falta %s", jar)
	}
	return []string{"-jar", jar}, nil
}
