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
// Un mundo existente no se borra: se mueve a world.bak-<fecha>, y su Nether y su End, si van aparte,
// a world.bak-<fecha>_nether y _the_end: así, al importar esa copia, vuelven los tres.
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

// Paper anterior a 26.1 guarda el Nether y el End en carpetas hermanas del mundo.
var dims = []string{"", "_nether", "_the_end"}

// tryImportWorld devuelve el error en vez de salir, para que siempre se limpie el temporal.
func tryImportWorld(d, src string) error { return replaceWorld(d, src, "world") }

// replaceWorld hace lo mismo dejando el mundo con el nombre level.
func replaceWorld(d, src, level string) error {
	if _, up := pidOf(d); up {
		return fmt.Errorf("apaga el servidor antes de cambiar el mundo")
	}
	unlock, err := lock(d)
	if err != nil {
		return err
	}
	defer unlock()
	src = filepath.Clean(expandHome(src))
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	stage := filepath.Join(d, ".import-tmp")
	os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if st.IsDir() {
		if err := notInside(d, src); err != nil {
			return err
		}
		err = copyTree(src, filepath.Join(stage, "world"))
		if _, e := os.Stat(filepath.Join(src, "level.dat")); e == nil { // eligió el mundo: sus dimensiones están al lado
			for _, dim := range dims[1:] {
				if _, e := os.Stat(src + dim); e == nil && err == nil {
					err = copyTree(src+dim, filepath.Join(stage, "world"+dim))
				}
			}
		}
	} else {
		err = unzip(src, stage)
	}
	if err != nil {
		return err
	}
	c, _ := tryCfg(d)
	w := findWorld(stage)
	if w == "" {
		return fmt.Errorf("no encontré level.dat: ¿es un mundo de Minecraft?")
	}
	if _, e := os.Stat(filepath.Join(w, "db")); (e == nil) != (c.Kind == bedrock) { // Bedrock guarda el mundo en una base de datos
		return fmt.Errorf("ese mundo es de la otra edición: los de Java y Bedrock no son compatibles")
	}
	dst, stamp := filepath.Join(d, level), ".bak-"+time.Now().Format("20060102-150405")
	if c.Kind == bedrock {
		dst = filepath.Join(d, "worlds", level)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
	}
	var moves [][2]string
	for _, dim := range dims {
		if _, err := os.Stat(dst + dim); err == nil {
			moves = append(moves, [2]string{dst + dim, dst + stamp + dim})
		}
	}
	for _, dim := range dims {
		if _, err := os.Stat(w + dim); err == nil {
			moves = append(moves, [2]string{w + dim, dst + dim})
		}
	}
	for i, m := range moves {
		if err := os.Rename(m[0], m[1]); err != nil {
			for i--; i >= 0; i-- {
				os.Rename(moves[i][1], moves[i][0]) // deshacer: el servidor conserva su mundo
			}
			return err
		}
	}
	if moves[0][0] == dst {
		fmt.Println("mundo anterior guardado en", dst+stamp)
	}
	pp := filepath.Join(d, "server.properties")
	props, _ := os.ReadFile(pp)
	if err := writeAtomic(pp, []byte(setProp(string(props), "level-name", level)), 0o644); err != nil {
		return err
	}
	fmt.Println("mundo listo")
	return nil
}

// notInside evita copiar una carpeta dentro de sí misma hasta llenar el disco.
func notInside(d, src string) error {
	real := func(p string) string {
		p, _ = filepath.Abs(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	if rel, err := filepath.Rel(real(src), real(d)); err == nil && filepath.IsLocal(rel) {
		return fmt.Errorf("esa carpeta contiene a este servidor: elige solo la carpeta del mundo")
	}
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
