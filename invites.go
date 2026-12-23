package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed guest.html
var guestPage string

const guestPort = 7879

var guestErr string // se llena si el puerto de invitados no se pudo abrir

// Invite es un código que deja a un amigo encender un servidor (solo encenderlo).
type Invite struct {
	Code    string    `json:"code"`
	Server  string    `json:"server"`
	Label   string    `json:"label"`
	Created time.Time `json:"created"`
}

var invMu sync.Mutex

func invitesPath() string { return filepath.Join(root(), "invites.json") }

func loadInvites() []Invite {
	inv := []Invite{}
	if b, err := os.ReadFile(invitesPath()); err == nil {
		json.Unmarshal(b, &inv)
	}
	return inv
}

func saveInvites(inv []Invite) error {
	b, _ := json.MarshalIndent(inv, "", " ")
	if err := os.MkdirAll(root(), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(invitesPath()+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(invitesPath()+".tmp", invitesPath())
}

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32 símbolos, sin 0/O ni 1/I

func newCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[b[i]&31]
	}
	return string(b[:4]) + "-" + string(b[4:])
}

func normCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			r -= 32
		}
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func findInvite(code string) (Invite, bool) {
	c := normCode(code)
	if len(c) != 8 {
		return Invite{}, false
	}
	invMu.Lock()
	defer invMu.Unlock()
	for _, i := range loadInvites() {
		if normCode(i.Code) == c {
			return i, true
		}
	}
	return Invite{}, false
}

func createInvite(server, label string) (Invite, error) {
	if !validName(server) {
		return Invite{}, fmt.Errorf("nombre inválido")
	}
	if _, err := tryCfg(filepath.Join(root(), server)); err != nil {
		return Invite{}, err
	}
	label = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, label))
	if r := []rune(label); len(r) > 30 {
		label = string(r[:30])
	}
	i := Invite{newCode(), server, label, time.Now()}
	invMu.Lock()
	defer invMu.Unlock()
	return i, saveInvites(append(loadInvites(), i))
}

func deleteInvite(code string) error {
	c := normCode(code)
	invMu.Lock()
	defer invMu.Unlock()
	keep := []Invite{}
	for _, i := range loadInvites() {
		if normCode(i.Code) != c {
			keep = append(keep, i)
		}
	}
	return saveInvites(keep)
}

// Freno a quien adivina códigos: 10 fallos en 5 minutos bloquean esa IP un rato.
// shortcut: detrás de un proxy o túnel todos comparten IP y un atacante bloquearía a tus amigos; ahí habría que leer X-Forwarded-For.
const (
	maxFails   = 10
	failWindow = 5 * time.Minute
)

var (
	failMu sync.Mutex
	fails  = map[string][]time.Time{}
)

func tooMany(ip string, now time.Time) bool {
	failMu.Lock()
	defer failMu.Unlock()
	keep := []time.Time{}
	for _, t := range fails[ip] {
		if now.Sub(t) < failWindow {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(fails, ip)
	} else {
		fails[ip] = keep
	}
	return len(keep) >= maxFails
}

func addFail(ip string, now time.Time) {
	failMu.Lock()
	defer failMu.Unlock()
	fails[ip] = append(fails[ip], now)
}

// guestMux es lo único que ven los amigos: la página y dos llamadas protegidas por código.
func guestMux() http.Handler {
	gate := func(h func(http.ResponseWriter, *http.Request, Invite)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			if tooMany(ip, time.Now()) {
				http.Error(w, "demasiados intentos, espera unos minutos", http.StatusTooManyRequests)
				return
			}
			inv, ok := findInvite(r.Header.Get("X-Code"))
			if !ok {
				addFail(ip, time.Now())
				http.Error(w, "código inválido", http.StatusForbidden)
				return
			}
			h(w, r, inv)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, guestPage)
	})
	mux.HandleFunc("/g/status", gate(func(w http.ResponseWriter, r *http.Request, inv Invite) {
		w.Header().Set("Content-Type", "application/json")
		d := filepath.Join(root(), inv.Server)
		c, err := tryCfg(d)
		if err != nil {
			http.Error(w, "ese servidor ya no existe", http.StatusNotFound)
			return
		}
		state := "detenido"
		if _, up := pidOf(d); up {
			state = "corriendo"
		}
		json.NewEncoder(w).Encode(map[string]any{"label": inv.Label, "server": inv.Server, "state": state, "port": c.Port})
	}))
	mux.HandleFunc("/g/start", gate(func(w http.ResponseWriter, r *http.Request, inv Invite) {
		if r.Method != http.MethodPost {
			http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, up := pidOf(filepath.Join(root(), inv.Server)); up {
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "msg": "Ya está encendido"})
			return
		}
		// a los amigos no se les muestra el detalle del error (rutas del dueño); el dueño lo ve en el log
		_, err := runSelf("start", inv.Server)
		msg := "Encendiendo… tarda un minuto en estar listo"
		if err != nil {
			msg = "No se pudo encender. Avísale al dueño."
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": err == nil, "msg": msg})
	}))
	return mux
}

func startGuest() {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", guestPort))
	if err != nil {
		guestErr = err.Error()
		return
	}
	s := &http.Server{Handler: guestMux(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second}
	go s.Serve(ln)
}
