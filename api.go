package main

// Rutas de la interfaz para exportar, abrir carpetas y elegir archivos.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type job struct {
	Done     int64    `json:"done"`
	Total    int64    `json:"total"`
	Running  bool     `json:"running"`
	Canceled bool     `json:"canceled"`
	Error    string   `json:"error"`
	Dest     string   `json:"dest"`
	Warn     []string `json:"warn"`
	cancel   context.CancelFunc
}

var (
	jobMu sync.Mutex
	jobs  = map[string]*job{}
	jobWG sync.WaitGroup

	verMu  sync.Mutex
	verIDs []string
	verAt  time.Time
)

func cachedVersions() ([]string, error) {
	verMu.Lock()
	defer verMu.Unlock()
	if verIDs != nil && time.Since(verAt) < time.Hour {
		return verIDs, nil
	}
	var m manifest
	if err := fetchJSON(manifestURL, &m); err != nil {
		return nil, err
	}
	verIDs, verAt = releaseIDs(m), time.Now()
	return verIDs, nil
}

// cleanStale borra restos de importaciones que se cortaron hace más de un día.
func cleanStale() {
	old, _ := filepath.Glob(filepath.Join(root(), ".import-*"))
	for _, p := range old {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.RemoveAll(p)
		}
	}
}

func startExport(name, d, dest string, o exportOpts) bool {
	jobMu.Lock()
	defer jobMu.Unlock()
	if j := jobs[name]; j != nil && j.Running {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{Running: true, Dest: expandHome(dest), cancel: cancel}
	jobs[name] = j
	jobWG.Add(1)
	go func() {
		defer jobWG.Done()
		defer cancel()
		warn, err := exportServer(ctx, d, dest, o, func(done, total int64) {
			jobMu.Lock()
			j.Done, j.Total = done, total
			jobMu.Unlock()
		})
		jobMu.Lock()
		defer jobMu.Unlock()
		j.Running, j.Warn = false, warn
		j.Canceled = errors.Is(err, context.Canceled)
		if err != nil && !j.Canceled {
			j.Error = err.Error()
		}
	}()
	return true
}

// cancelExports espera a que se borren los .part antes de cerrar.
func cancelExports() {
	jobMu.Lock()
	for _, j := range jobs {
		j.cancel()
	}
	jobMu.Unlock()
	jobWG.Wait()
}

func extraRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, reply func(http.ResponseWriter, any)) {
	mux.HandleFunc("/api/export", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Name, Dest string
			Opts       exportOpts
		}
		if !readBody(w, r, &q) {
			return
		}
		d, _, ok := srv(w, q.Name)
		if !ok {
			return
		}
		if !startExport(q.Name, d, q.Dest, q.Opts) {
			http.Error(w, "ya se está exportando", http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/export/status", guard(func(w http.ResponseWriter, r *http.Request) {
		jobMu.Lock()
		defer jobMu.Unlock()
		reply(w, jobs[r.URL.Query().Get("name")])
	}))
	mux.HandleFunc("/api/export/cancel", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name string }
		if !readBody(w, r, &q) {
			return
		}
		jobMu.Lock()
		defer jobMu.Unlock()
		if j := jobs[q.Name]; j != nil {
			j.cancel()
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/pick", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Save bool
			Name string
		}
		if !readBody(w, r, &q) {
			return
		}
		home, _ := os.UserHomeDir()
		dir := home
		for _, n := range []string{"Downloads", "Descargas"} {
			if _, err := os.Stat(filepath.Join(home, n)); err == nil {
				dir = filepath.Join(home, n)
			}
		}
		suggest := dir + string(os.PathSeparator)
		if q.Save && validName(q.Name) {
			suggest += q.Name + "-" + time.Now().Format("20060102-1504") + ".zip"
		}
		path := suggest
		if r.URL.Query().Get("suggest") == "" {
			p, err := pickPath(q.Save, suggest)
			if err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			path = p
		}
		reply(w, map[string]any{"path": path})
	}))
	mux.HandleFunc("/api/open", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name, What string }
		if !readBody(w, r, &q) {
			return
		}
		d, _, ok := srv(w, q.Name)
		if !ok {
			return
		}
		rel, known := map[string]string{"folder": "", "props": "server.properties", "logs": "logs", "config": "config"}[q.What]
		p := filepath.Join(d, rel)
		if _, err := os.Stat(p); !known || err != nil {
			http.Error(w, "todavía no existe: enciende el servidor una vez", http.StatusNotFound)
			return
		}
		if err := openPath(p); err != nil {
			http.Error(w, "no pude abrirlo: "+err.Error(), http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
}
