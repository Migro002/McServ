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
	if _, up := pidOf(d); up {
		die(fmt.Errorf("detén el servidor antes de importar"))
	}
	src = strings.TrimPrefix(src, "file://")
	if strings.HasPrefix(src, "~/") {
		home, _ := os.UserHomeDir()
		src = filepath.Join(home, src[2:])
	}
	st, err := os.Stat(src)
	if err != nil {
		die(err)
	}
	stage := filepath.Join(d, ".import-tmp")
	os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if st.IsDir() {
		copyTree(src, stage)
	} else {
		unzip(src, stage)
	}
	w := findWorld(stage)
	if w == "" {
		die(fmt.Errorf("no encontré level.dat: ¿es un mundo de Minecraft Java?"))
	}
	dst := filepath.Join(d, "world")
	if _, err := os.Stat(dst); err == nil {
		bak := dst + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.Rename(dst, bak); err != nil {
			die(err)
		}
		fmt.Println("mundo anterior guardado en", bak)
	}
	if err := os.Rename(w, dst); err != nil {
		die(err)
	}
	pp := filepath.Join(d, "server.properties")
	props, _ := os.ReadFile(pp)
	if err := os.WriteFile(pp, []byte(setProp(string(props), "level-name", "world")), 0o644); err != nil {
		die(err)
	}
	fmt.Println("mundo importado")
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

func copyTree(src, dst string) {
	err := filepath.WalkDir(src, func(p string, e fs.DirEntry, err error) error {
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
	if err != nil {
		die(err)
	}
}

func unzip(src, dst string) {
	z, err := zip.OpenReader(src)
	if err != nil {
		die(fmt.Errorf("no es una carpeta ni un .zip válido: %v", err))
	}
	defer z.Close()
	for _, f := range z.File {
		t := filepath.Join(dst, f.Name)
		if !strings.HasPrefix(t, dst+string(os.PathSeparator)) { // zip-slip: nada fuera de dst
			die(fmt.Errorf("zip con ruta peligrosa: %q", f.Name))
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(t, 0o755); err != nil {
				die(err)
			}
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		in, err := f.Open()
		if err != nil {
			die(err)
		}
		err = writeFile(t, in)
		in.Close()
		if err != nil {
			die(err)
		}
	}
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
