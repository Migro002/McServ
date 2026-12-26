package main

// Whitelist, administradores y bloqueos. Encendido se usa la consola (así actúa al momento y no se
// pisan los archivos que Minecraft tiene en memoria); apagado, sus archivos JSON.

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type peopleList struct{ file, add, remove string }

var peopleLists = map[string]peopleList{
	"whitelist": {"whitelist.json", "whitelist add", "whitelist remove"},
	"ops":       {"ops.json", "op", "deop"},
	"banned":    {"banned-players.json", "ban", "pardon"},
	"ips":       {"banned-ips.json", "ban-ip", "pardon-ip"},
}

var mojangAPI = "https://api.mojang.com/users/profiles/minecraft/"

func readPeople(d, file string) (es []map[string]any, err error) {
	b, err := os.ReadFile(filepath.Join(d, file))
	if os.IsNotExist(err) || err == nil && strings.TrimSpace(string(b)) == "" {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &es)
	}
	if err != nil {
		return nil, fmt.Errorf("no pude leer %s: %v", file, err)
	}
	return es, nil
}

func who(e map[string]any) string {
	for _, k := range []string{"name", "ip"} {
		if s, _ := e[k].(string); s != "" {
			return s
		}
	}
	return ""
}

func peopleOf(d string, c Config) map[string]any {
	if c.Kind == bedrock {
		return bedrockPeople(d, c)
	}
	_, ps := readProps(d, c)
	v := mcVersion(d, c)
	def := strconv.FormatBool(!before(v, "26.3")) // desde ahí Minecraft la trae activada
	out := map[string]any{
		"on":      propValue(ps, "white-list", def) == "true",
		"offline": c.Offline,
		"legacy":  before(v, "1.7.6"), // sus listas son .txt con otro formato
	}
	for name, l := range peopleLists {
		names := []string{}
		es, err := readPeople(d, l.file)
		if err != nil {
			out["error"] = err.Error()
		}
		for _, e := range es {
			if n := who(e); n != "" {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		out[name] = names
	}
	return out
}

// offlineUUID es el que usa Minecraft en modo no premium: MD5 de "OfflinePlayer:<nombre>" como UUID v3.
func offlineUUID(name string) string {
	h := md5.Sum([]byte("OfflinePlayer:" + name))
	h[6], h[8] = h[6]&0x0f|0x30, h[8]&0x3f|0x80
	return dashed(fmt.Sprintf("%x", h))
}

func dashed(h string) string {
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// profile averigua el UUID y el nombre exacto de una cuenta oficial.
func profile(name string) (uuid, exact string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := httpGet(ctx, mojangAPI+name)
	if err != nil {
		return "", "", fmt.Errorf("no pude consultar a Mojang (¿hay internet?): %v", err)
	}
	defer r.Body.Close()
	var p struct{ ID, Name string }
	switch {
	case r.StatusCode == http.StatusNotFound || r.StatusCode == http.StatusNoContent:
		return "", "", fmt.Errorf("no existe ninguna cuenta de Minecraft llamada %s", name)
	case r.StatusCode != 200:
		return "", "", fmt.Errorf("Mojang respondió %s: prueba más tarde", r.Status)
	case json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&p) != nil || len(p.ID) != 32 || !playerRe.MatchString(p.Name):
		return "", "", errors.New("respuesta de Mojang no reconocida")
	}
	return dashed(p.ID), p.Name, nil
}

func setPerson(d string, c Config, list, name string, add bool) error {
	if c.Kind == bedrock {
		return setBedrockPerson(d, c, list, name, add)
	}
	l, ok := peopleLists[list]
	switch {
	case !ok:
		return errBadRequest
	case list == "ips" && net.ParseIP(name) == nil:
		return fmt.Errorf("%q no es una dirección IP", name)
	case list != "ips" && !playerRe.MatchString(name):
		return fmt.Errorf("%q no es un nombre de jugador (letras, números y _, hasta 16)", name)
	}
	up, unlock, err := quiet(d)
	if err != nil {
		return err
	}
	defer unlock()
	known := "" // los de Bedrock no existen para Mojang: su UUID lo da Floodgate
	if strings.HasPrefix(name, ".") {
		playersMu.Lock()
		known = loadPlayers(d)[name].UUID // basta con que lo haya intentado
		playersMu.Unlock()
		if known == "" {
			known = cachedUUID(d, name)
		}
		if known == "" && add && up && list == "whitelist" {
			l.add = "fwhitelist add" // Floodgate busca a quien ya jugó en cualquier servidor con Geyser
		} else if known == "" && add {
			return fmt.Errorf("mcserv todavía no conoce a %s: tiene que entrar antes una vez, con mcserv abierto. Escribe el nombre como sale en la lista de jugadores, con el punto y con _ en lugar de espacios", name)
		}
	}
	legacy := before(mcVersion(d, c), "1.7.6")
	same := func(e map[string]any) bool { return strings.EqualFold(who(e), name) }
	// En no premium, la consola calcula el UUID de quien nunca ha entrado con su nombre en minúsculas,
	// y «Ana» quedaría en la lista sin poder entrar. La whitelist se puede escribir y recargar.
	reload := up && list == "whitelist" && (known != "" || c.Offline && !strings.HasPrefix(name, ".")) && !legacy
	if up && !reload {
		cmd := l.remove
		if add {
			cmd = l.add
		}
		if err := sendCmd(d, cmd+" "+name); err != nil || legacy {
			return err
		}
		for i := 0; i < 25; i++ { // Minecraft guarda el archivo al cumplir la orden
			time.Sleep(200 * time.Millisecond)
			es, err := readPeople(d, l.file)
			i := slices.IndexFunc(es, same)
			if err != nil || (i >= 0) != add {
				continue
			}
			if low := strings.ToLower(name); add && c.Offline && low != name && es[i]["uuid"] == offlineUUID(low) {
				sendCmd(d, l.remove+" "+name) // ops y bloqueos no se pueden recargar
				return fmt.Errorf("%s todavía no ha entrado nunca: espera a que entre una vez o repítelo con el servidor apagado", name)
			}
			return nil
		}
		if l.add == "fwhitelist add" {
			return fmt.Errorf("no encuentro a %s: revisa el nombre y pídele que intente entrar una vez. Si sigue igual, desactiva la whitelist un momento, que entre, añádelo y vuelve a activarla", name)
		}
		return fmt.Errorf("el servidor no confirmó el cambio: mira la respuesta en la Consola o repítelo con el servidor apagado")
	}
	if legacy {
		return fmt.Errorf("en esta versión enciende el servidor para cambiar esta lista")
	}
	es, err := readPeople(d, l.file)
	if err != nil {
		return err // no pisar un archivo que no se entiende
	}
	var e map[string]any
	if add {
		e = map[string]any{"ip": name}
		if list != "ips" {
			uuid := offlineUUID(name)
			if known != "" {
				uuid = known
			} else if !c.Offline {
				if uuid, name, err = profile(name); err != nil {
					return err
				}
			}
			e = map[string]any{"uuid": uuid, "name": name}
		}
		switch list {
		case "ops":
			e["level"], e["bypassesPlayerLimit"] = 4, false
		case "banned", "ips":
			e["created"], e["source"], e["expires"], e["reason"] = time.Now().Format("2006-01-02 15:04:05 -0700"), "mcserv", "forever", "Banned by an operator."
		}
	}
	es = slices.DeleteFunc(es, same) // también al añadir: su UUID cambia si se pasó de premium a no premium
	if add {
		es = append(es, e)
	}
	if es == nil {
		es = []map[string]any{}
	}
	b, _ := json.MarshalIndent(es, "", "  ")
	if err := writeAtomic(filepath.Join(d, l.file), b, 0o644); err != nil || !reload {
		return err
	}
	return sendCmd(d, "whitelist reload")
}

func setWhitelist(d string, c Config, on bool) error {
	if c.Kind == bedrock {
		return setAllowlist(d, c, on)
	}
	up, unlock, err := quiet(d)
	if err != nil {
		return err
	}
	defer unlock()
	p := filepath.Join(d, "server.properties")
	props, _ := readProps(d, c)
	if up {
		// Al cumplir la orden, Minecraft reescribe el archivo con lo que leyó al arrancar y borraría
		// los ajustes guardados después: se espera a que lo haga y se vuelven a poner.
		old, _ := os.Stat(p)
		if err := sendCmd(d, "whitelist "+map[bool]string{true: "on", false: "off"}[on]); err != nil {
			return err
		}
		for i := 0; i < 10; i++ {
			time.Sleep(200 * time.Millisecond)
			if st, err := os.Stat(p); err == nil && old != nil && !st.ModTime().Equal(old.ModTime()) {
				time.Sleep(200 * time.Millisecond) // que termine de escribirlo
				break
			}
		}
	}
	return writeAtomic(p, []byte(setProp(string(props), "white-list", strconv.FormatBool(on))), 0o644)
}
