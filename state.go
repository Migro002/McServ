package main

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Estados de un servidor. "detenido" y "corriendo" son los de siempre.
const (
	stOff      = "detenido"
	stStarting = "iniciando"
	stUp       = "corriendo"
	stStopping = "deteniendo"
	stError    = "error"
)

type probe struct {
	pid             int
	off             int64
	ready, stopping bool
	busy            time.Duration
	at              time.Time
	cpu             float64
}

var (
	probeMu sync.Mutex
	probes  = map[string]*probe{}
)

// scan lee solo lo nuevo del log, con memoria fija.
func (p *probe) scan(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() == p.off {
		return
	} else if st.Size() < p.off {
		p.off, p.ready, p.stopping = 0, false, false
	}
	f.Seek(p.off, io.SeekStart)
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			return // línea a medias: se lee en la próxima
		}
		p.off += int64(len(line))
		msg := infoMsg(string(line))
		switch {
		case strings.HasPrefix(msg, "Done ("), msg == "Server started.":
			p.ready = true
		case strings.HasPrefix(msg, "Stopping server"), strings.HasPrefix(msg, "Server stop requested"), strings.HasPrefix(msg, "Stopping the server"):
			p.stopping = true
		case strings.HasPrefix(msg, "Starting minecraft server version"):
			p.ready, p.stopping = false, false
		}
	}
}

// sample calcula la RAM residente y el % de CPU (sobre todo el equipo).
func (p *probe) sample(now time.Time) int64 {
	busy, rss, ok := procStats(p.pid)
	if !ok {
		return 0
	}
	if dt := now.Sub(p.at); dt >= time.Second {
		if !p.at.IsZero() {
			p.cpu = 100 * float64(busy-p.busy) / float64(dt) / float64(runtime.NumCPU())
		}
		p.busy, p.at = busy, now
	}
	return rss
}

// status devuelve el estado real del servidor y lo que consume.
func status(d string) (state string, rss int64, cpu float64) {
	pid, up := pidOf(d)
	if pid == 0 {
		return stOff, 0, 0
	}
	probeMu.Lock()
	defer probeMu.Unlock()
	p := probes[d]
	if p == nil || p.pid != pid {
		p = &probe{pid: pid}
		probes[d] = p
	}
	p.scan(filepath.Join(d, "latest.out"))
	switch {
	case !up && p.stopping:
		return stOff, 0, 0
	case !up:
		return stError, 0, 0 // el proceso murió sin que nadie lo apagara
	}
	rss = p.sample(time.Now())
	switch {
	case p.stopping:
		return stStopping, rss, p.cpu
	case !p.ready:
		return stStarting, rss, p.cpu
	}
	return stUp, rss, p.cpu
}

// logChunk devuelve el log desde from. Si el archivo cambió o el atraso es grande, solo la cola.
func logChunk(path string, from int64, id uint64) (b []byte, next int64, newID uint64, reset bool) {
	const max = 64 << 10
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, 0, true
	}
	newID = fileID(f, st)
	if reset = newID != id || from < 0 || from > st.Size() || st.Size()-from > max; reset {
		from = st.Size() - max
		if from < 0 {
			from = 0
		}
	}
	f.Seek(from, io.SeekStart)
	b, _ = io.ReadAll(io.LimitReader(f, max))
	if i := strings.LastIndexByte(string(b), '\n'); i >= 0 {
		b = b[:i+1]
	} else if len(b) < max {
		b = nil
	}
	return b, from + int64(len(b)), newID, reset
}
