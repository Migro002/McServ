package main

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// importWorld deja el mundo de src (carpeta o .zip) como d/world y apunta level-name a él.
// Un mundo existente no se borra: se mueve a world.bak-<fecha>.
func importWorld(d, src string) {
	if err := tryImportWorld(d, src); err != nil {
		die(err)
	}
}

func expandHome(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`) // «Copiar como ruta» de Windows la entrecomilla
	p = strings.TrimPrefix(p, "file://")
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[2:])
	}
	return p
}

// tryImportWorld devuelve el error en vez de salir, para que siempre se limpie el temporal.
func tryImportWorld(d, src string) error {
	if _, up := pidOf(d); up {
		return fmt.Errorf("detén el servidor antes de importar")
	}
	unlock, err := lock(d)
	if err != nil {
		return err
	}
	defer unlock()
	src = expandHome(src)
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	stage := filepath.Join(d, ".import-tmp")
	os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if st.IsDir() {
		err = copyTree(src, stage)
	} else {
		err = unzip(src, stage)
	}
	if err != nil {
		return err
	}
	w := findWorld(stage)
	if w == "" {
		return fmt.Errorf("no encontré level.dat: ¿es un mundo de Minecraft Java?")
	}
	dst, bak := filepath.Join(d, "world"), ""
	if _, err := os.Stat(dst); err == nil {
		bak = dst + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.Rename(dst, bak); err != nil {
			return err
		}
		fmt.Println("mundo anterior guardado en", bak)
	}
	if err := os.Rename(w, dst); err != nil {
		if bak != "" {
			os.Rename(bak, dst) // deshacer: el servidor conserva su mundo
		}
		return err
	}
	pp := filepath.Join(d, "server.properties")
	props, _ := os.ReadFile(pp)
	if err := writeAtomic(pp, []byte(setProp(string(props), "level-name", "world")), 0o644); err != nil {
		return err
	}
	fmt.Println("mundo importado")
	return nil
}

// findWorld devuelve la carpeta con level.dat menos profunda (el zip puede traer una carpeta envolvente).
func findWorld(root string) (best string) {
	filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && e.Name() == "level.dat" {
			if dir := filepath.Dir(p); best == "" || len(dir) < len(best) {
				best = dir
			}
		}
		return nil
	})
	return
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		switch {
		case e.IsDir():
			return os.MkdirAll(t, 0o755)
		case e.Type().IsRegular():
			in, err := os.Open(p)
			if err != nil {
				return err
			}
			defer in.Close()
			return writeFile(t, in)
		}
		return nil // shortcut: ignora enlaces simbólicos, un mundo normal no los trae
	})
}

func unzip(src, dst string) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("no es una carpeta ni un .zip válido: %v", err)
	}
	defer z.Close()
	for _, f := range z.File {
		t := filepath.Join(dst, f.Name)
		if !strings.HasPrefix(t, dst+string(os.PathSeparator)) { // zip-slip: nada fuera de dst
			return fmt.Errorf("zip con ruta peligrosa: %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(t, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFile(t, in)
		in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
