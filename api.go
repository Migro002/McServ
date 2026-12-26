package main

// Rutas de la interfaz para exportar, abrir carpetas y elegir archivos.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

var (
	errBusy       = errors.New("ya hay una operación igual en curso")
	errBadRequest = errors.New("petición inválida")
)

func cutJava(key string) (string, bool) { return strings.CutPrefix(key, "java/") }

func anyRunning(prefix string) bool {
	jobMu.Lock()
	defer jobMu.Unlock()
	for k, j := range jobs {
		if j.Running && strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// startJob corre una tarea larga en segundo plano, con progreso y cancelación.
func startJob(key, dest string, run func(context.Context, func(int64, int64)) ([]string, error)) bool {
	jobMu.Lock()
	defer jobMu.Unlock()
	if j := jobs[key]; j != nil && j.Running {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{Running: true, Dest: dest, cancel: cancel}
	jobs[key] = j
	jobWG.Add(1)
	go func() {
		defer jobWG.Done()
		defer cancel()
		warn, err := run(ctx, func(done, total int64) {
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
			log.Println(key+":", err)
		}
	}()
	return true
}

func cancelJob(key string) {
	jobMu.Lock()
	defer jobMu.Unlock()
	if j := jobs[key]; j != nil {
		j.cancel()
	}
}

// cancelJobs espera a que cada tarea limpie antes de cerrar.
func cancelJobs() {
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
		if !startJob("export/"+q.Name, expandHome(q.Dest), func(ctx context.Context, progress func(int64, int64)) ([]string, error) {
			return exportServer(ctx, d, q.Dest, q.Opts, progress)
		}) {
			http.Error(w, "ya se está exportando", http.StatusConflict)
			return
		}
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/export/status", guard(func(w http.ResponseWriter, r *http.Request) {
		jobMu.Lock()
		defer jobMu.Unlock()
		reply(w, jobs["export/"+r.URL.Query().Get("name")])
	}))
	mux.HandleFunc("/api/export/cancel", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name string }
		if !readBody(w, r, &q) {
			return
		}
		cancelJob("export/" + q.Name)
		reply(w, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/pick", guard(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Save bool
			Name string
			Ext  string // "zip" o "mrpack"
		}
		if !readBody(w, r, &q) {
			return
		}
		if q.Ext != "mrpack" {
			q.Ext = "zip"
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
			suggest += q.Name + "-" + time.Now().Format("20060102-1504") + "." + q.Ext
		}
		path := suggest
		if r.URL.Query().Get("suggest") == "" {
			p, err := pickPath(q.Save, suggest, q.Ext)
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
