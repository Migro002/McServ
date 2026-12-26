package main

// Mods y plugins que su autor publica en GitHub Releases.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	githubAPI  = "https://api.github.com/repos/"
	githubLink = "https://github.com/"
	repoRe     = regexp.MustCompile(`^(?:https?://)?(?:www\.)?(?:github\.com/)?([A-Za-z0-9-]{1,39})/([A-Za-z0-9._-]{1,100})(?:[/?#].*)?$`)
)

type ghAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // «sha256:…»; GitHub no la da en los archivos anteriores a junio de 2025
	URL    string `json:"browser_download_url"`
}

type ghRelease struct {
	Tag    string    `json:"tag_name"`
	Pre    bool      `json:"prerelease"`
	Draft  bool      `json:"draft"`
	Assets []ghAsset `json:"assets"`
}

// githubJars da los .jar de la última versión que los tenga; las de prueba, solo si no hay otra.
func githubJars(ctx context.Context, link string) (repo string, rel ghRelease, err error) {
	m := repoRe.FindStringSubmatch(strings.TrimSpace(link))
	if m == nil || strings.Trim(m[2], ".") == "" {
		return "", rel, errors.New("escribe la dirección del proyecto, por ejemplo https://github.com/autor/proyecto")
	}
	repo = m[1] + "/" + strings.TrimSuffix(m[2], ".git")
	var rs []ghRelease
	if err := getJSON(ctx, githubAPI+repo+"/releases?per_page=30", &rs); err != nil {
		return "", rel, fmt.Errorf("no pude ver las versiones de %s: comprueba la dirección; si es correcta, espera una hora, porque GitHub limita las consultas (%w)", repo, err)
	}
	for _, r := range rs {
		var jars []ghAsset
		for _, a := range r.Assets {
			if validJar(a.Name) && !strings.HasSuffix(a.Name, "-sources.jar") && !strings.HasSuffix(a.Name, "-javadoc.jar") {
				jars = append(jars, a)
			}
		}
		if r.Assets = jars; r.Draft || len(jars) == 0 {
			continue
		}
		if !r.Pre {
			return repo, r, nil
		}
		if rel.Tag == "" {
			rel = r
		}
	}
	if rel.Tag == "" {
		return "", rel, fmt.Errorf("%s no publica archivos .jar en sus versiones de GitHub", repo)
	}
	return repo, rel, nil
}

func installGithub(ctx context.Context, d string, c Config, link, name string, progress func(done, total int64)) ([]string, error) {
	repo, rel, err := githubJars(ctx, link)
	if err != nil {
		return nil, err
	}
	for _, a := range rel.Assets {
		if a.Name != name {
			continue
		}
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || len(sum) != 64 || !strings.HasPrefix(a.URL, githubLink) {
			return nil, errors.New("GitHub no da una huella para comprobar este archivo: descárgalo tú desde su página y arrástralo aquí")
		}
		f := mrFile{URL: a.URL, Filename: a.Name, Size: a.Size}
		f.Hashes.SHA512 = sum // downloadVerified distingue SHA-256 de SHA-512 por su longitud
		ch := change{direct: &f}
		for _, old := range []string{a.Name, a.Name + modOff} {
			if _, err := os.Stat(filepath.Join(d, c.ModsDir(), old)); err == nil {
				ch.old = old
			}
		}
		if err := applyMods(ctx, d, c, []change{ch}, "instalar "+a.Name+" de GitHub", progress); err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("Instalado %s, de %s %s", a.Name, repo, rel.Tag)}, nil
	}
	return nil, errors.New("ese archivo ya no está en la última versión: búscalo otra vez")
}
