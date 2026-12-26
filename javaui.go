package main

import (
	"context"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
)

type javaNeed struct {
	Name   string `json:"name"`
	Need   int    `json:"need"`
	Pinned string `json:"pinned"`
	Use    string `json:"use"`
	Error  string `json:"error"`
}

func javaRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	mux.HandleFunc("/api/java", guard(func(w http.ResponseWriter, r *http.Request) {
		found, onPath := detectJava()
		var servers []javaNeed
		for _, n := range serverNames() {
			d := filepath.Join(root(), n)
			c, err := tryCfg(d)
			if err != nil || c.Kind == bedrock {
				continue
			}
			s := javaNeed{Name: n, Need: requiredFor(d, c), Pinned: c.JavaPath}
			if s.Use, err = pickJava(s.Need, c.JavaPath, found, onPath); err != nil {
				s.Error = err.Error()
			}
			servers = append(servers, s)
		}
		running := map[string]job{}
		jobMu.Lock()
		for k, j := range jobs {
			if m, ok := cutJava(k); ok {
				running[m] = *j
			}
		}
		jobMu.Unlock()
		reply(w, map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "memory": totalMemory(), "runtimes": found, "onPath": onPath, "servers": servers, "jobs": running})
	}))

	// post: todas las acciones reciben {major} o {name, path}.
	post := func(path string, f func(major int, name, javaPath string) (any, error)) {
		mux.HandleFunc(path, guard(func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				Major      int
				Name, Path string
			}
			if !readBody(w, r, &q) {
				return
			}
			v, err := f(q.Major, q.Name, q.Path)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			reply(w, v)
		}))
	}
	ok := map[string]any{"ok": true}
	post("/api/java/install", func(major int, _, _ string) (any, error) {
		if major < 8 || major > 99 {
			return nil, errBadRequest
		}
		if anyRunning("java/") { // una descarga de Java a la vez
			return nil, errBusy
		}
		startJob("java/"+strconv.Itoa(major), "", func(ctx context.Context, progress func(int64, int64)) ([]string, error) {
			return nil, installJava(ctx, major, progress)
		})
		return ok, nil
	})
	post("/api/java/cancel", func(major int, _, _ string) (any, error) {
		cancelJob("java/" + strconv.Itoa(major))
		return ok, nil
	})
	post("/api/java/remove", func(major int, _, _ string) (any, error) { return ok, removeJava(major) })
	post("/api/java/pin", func(_ int, name, javaPath string) (any, error) {
		if !validName(name) {
			return nil, errBadRequest
		}
		d := filepath.Join(root(), name)
		c, err := tryCfg(d)
		if err != nil {
			return nil, err
		}
		if found, _ := detectJava(); javaPath != "" && !slices.ContainsFunc(found, func(j javaRT) bool { return j.Path == javaPath }) {
			return nil, errBadRequest
		}
		c.JavaPath = javaPath
		return ok, writeCfg(d, c)
	})
	// buscar actualizaciones solo cuando se pide: nada de consultas de fondo
	post("/api/java/updates", func(int, string, string) (any, error) {
		found, _ := detectJava()
		newer := map[int]string{}
		for _, j := range found {
			if !j.Managed {
				continue
			}
			t, err := latestTemurin(context.Background(), j.Major)
			if err != nil {
				return nil, err
			}
			if t.Release != j.Release {
				newer[j.Major] = t.Release
			}
		}
		return newer, nil
	})
}
