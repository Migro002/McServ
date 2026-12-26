package main

// «Juego en este PC»: que el servidor estorbe menos al juego que corre en el mismo equipo.

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"time"
)

func memArgs(c Config) []string {
	if !c.Gaming {
		return []string{"-Xms" + c.RAM, "-Xmx" + c.RAM}
	}
	// Sin -Xms java empieza con poco; G1 con recolección periódica devuelve al sistema lo que sobra.
	// Un Java viejo ignora las opciones que no conoce en vez de negarse a arrancar.
	args := []string{"-Xmx" + c.RAM, "-XX:+IgnoreUnrecognizedVMOptions", "-XX:+UseG1GC", "-XX:G1PeriodicGCInterval=60000",
		"-XX:MinHeapFreeRatio=10", "-XX:MaxHeapFreeRatio=30"} // sin estas dos no la soltaba: medido con Minecraft 1.21.11
	if n := runtime.NumCPU(); n > 2 {
		args = append(args, "-XX:ActiveProcessorCount="+strconv.Itoa(max(2, n/2)))
	}
	return args
}

// gamingMax: valores más altos se bajan a estos mientras el modo está activo.
var gamingMax = map[string]int{"view-distance": 6, "simulation-distance": 5, "tick-distance": 4, "pause-when-empty-seconds": 60}

// setGaming cambia el modo y ajusta server.properties, recordando lo anterior en c.Before.
func setGaming(d string, c *Config, on bool) error {
	if c.Gaming == on {
		return nil
	}
	known, _ := settingsOf(d, *c)
	vals, old := map[string]string{}, map[string]string{}
	for key, top := range gamingMax {
		i := slices.IndexFunc(known, func(s setting) bool { return s.Key == key })
		if i < 0 {
			continue
		}
		cur, low := known[i].Value, strconv.Itoa(top)
		if on {
			// pausa: 0 o negativo es «nunca»
			if n, err := strconv.Atoi(cur); err == nil && (n > top || n <= 0) {
				vals[key], old[key] = low, cur
			}
		} else if was := c.Before[key]; was != "" && cur == low { // si el usuario lo cambió después, manda lo suyo
			vals[key] = was
		}
	}
	if err := applySettings(d, *c, vals); err != nil {
		return err
	}
	c.Gaming, c.Before = on, old
	return nil
}

// onlineCount pregunta al servidor cuántos jugadores tiene, como hace la lista de Minecraft.
// ok es false si no responde o no lo dice.
func onlineCount(port int) (n int, ok bool) {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 2*time.Second)
	if err != nil {
		return 0, false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	hello := append([]byte{0, 0, 9}, "localhost"...)                 // saludo, protocolo 0
	hello = append(hello, byte(port>>8), byte(port), 1)              // 1 = pedir estado
	hello = append([]byte{byte(len(hello))}, append(hello, 1, 0)...) // y la petición, vacía
	if _, err := c.Write(hello); err != nil {
		return 0, false
	}
	r := bufio.NewReader(io.LimitReader(c, 1<<20))
	for i := 0; i < 2; i++ { // tamaño e identificador del paquete
		if _, err := binary.ReadUvarint(r); err != nil {
			return 0, false
		}
	}
	size, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, false
	}
	var s struct{ Players *struct{ Online *int } }
	if json.NewDecoder(io.LimitReader(r, int64(size))).Decode(&s) != nil || s.Players == nil || s.Players.Online == nil {
		return 0, false
	}
	return *s.Players.Online, true
}

// idleFor lleva desde cuándo está vacío cada servidor y dice si ya toca apagarlo.
func idleFor(empty map[string]time.Time, name string, confirmed bool, limit time.Duration, now time.Time) bool {
	if !confirmed {
		delete(empty, name)
		return false
	}
	if _, ok := empty[name]; !ok {
		empty[name] = now
	}
	if now.Sub(empty[name]) < limit {
		return false
	}
	delete(empty, name)
	return true
}

// idleWatch apaga los servidores vacíos que lo tengan activado. Solo corre con mcserv abierto, y si el
// servidor no confirma que está vacío no se toca.
func idleWatch() {
	empty := map[string]time.Time{}
	for {
		time.Sleep(20 * time.Second)
		for _, name := range serverNames() {
			d := filepath.Join(root(), name)
			c, err := tryCfg(d)
			vacant := false
			if err == nil && c.IdleStop > 0 {
				if state, _, _ := status(d); state == stUp {
					if c.Kind == bedrock {
						vacant = bedrockOnline(d) == 0
					} else {
						n, ok := onlineCount(c.Port)
						vacant = ok && n == 0
					}
				}
			}
			if idleFor(empty, name, vacant, time.Duration(c.IdleStop)*time.Minute, time.Now()) {
				log.Printf("%s: %d min sin jugadores, se apaga", name, c.IdleStop)
				if out, err := runSelf("stop", name); err != nil {
					log.Printf("stop %s: %s", name, out)
				}
			}
		}
	}
}
