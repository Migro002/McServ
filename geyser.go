package main

// Geyser deja entrar a jugadores de Bedrock en un servidor Java; Floodgate les ahorra la cuenta de Java.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	geyserID     = "wKkoqHrH"
	floodgateID  = "bWrNNfkb" // para Fabric; el plugin solo está en geysermc.org
	viaVersionID = "P1OZGk5p"
	floodgateJar = "floodgate-spigot.jar"
)

var (
	geyserAPI = "https://download.geysermc.org/v2/projects/floodgate/versions/"
	geyserRe  = regexp.MustCompile(`(?i)^geyser-.*\.jar$`)
)

// geyserPort es el puerto de Bedrock si Geyser está puesto y activo; 0 si no, o si no lo puso mcserv.
func geyserPort(d string, c Config) int {
	if c.Geyser > 0 && slices.ContainsFunc(listMods(d, c), func(m modFile) bool { return geyserRe.MatchString(m.Name) }) {
		return c.Geyser
	}
	return 0
}

// portFree: Bedrock usa el mismo puerto en TCP, para la entrada, y en UDP, para la partida.
func portFree(port int) bool {
	t, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	defer t.Close()
	u, err := net.ListenPacket("udp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	u.Close()
	return true
}

// usedPorts son los puertos de todos los servidores, encendidos o no.
func usedPorts() map[int]bool {
	used := map[int]bool{}
	for _, r := range listRows() {
		used[r.Port], used[r.Geyser] = true, true
	}
	return used
}

// floodgatePlugin devuelve la última versión para Paper, o false si ya está puesta.
func floodgatePlugin(ctx context.Context, dir string) (ch change, need bool, err error) {
	var b struct {
		Version   string
		Build     int
		Downloads map[string]struct{ Name, SHA256 string }
	}
	if err := getJSON(ctx, geyserAPI+"latest/builds/latest", &b); err != nil {
		return ch, false, fmt.Errorf("no pude consultar Floodgate en geysermc.org: %w", err)
	}
	sum := b.Downloads["spigot"].SHA256
	if len(sum) != 2*sha256.Size || !bedrockVerRe.MatchString(b.Version) {
		return ch, false, errors.New("geysermc.org no dio una descarga de Floodgate que se pueda verificar")
	}
	if _, err := os.Stat(filepath.Join(dir, floodgateJar+modOff)); err == nil {
		return ch, false, errors.New("Floodgate está desactivado: actívalo en la lista")
	}
	if have, err := os.ReadFile(filepath.Join(dir, floodgateJar)); err == nil {
		if h := sha256.Sum256(have); hex.EncodeToString(h[:]) == sum {
			return ch, false, nil
		}
		ch.old = floodgateJar
	}
	ch.v.ID, ch.v.ProjectID = "Floodgate", "Floodgate"
	f := mrFile{URL: fmt.Sprintf("%s%s/builds/%d/downloads/spigot", geyserAPI, b.Version, b.Build), Filename: floodgateJar}
	f.Hashes.SHA512 = sum // downloadVerified distingue SHA-256 de SHA-512 por su longitud
	ch.direct = &f
	return ch, true, nil
}

// installGeyser pone Geyser y lo que necesita, o lo actualiza si ya está.
func installGeyser(ctx context.Context, d string, c Config, progress func(done, total int64)) ([]string, error) {
	// En NeoForge 26.4.1 (beta) Geyser 2.13.0 tumba el servidor en cuanto entra alguien; en Quilt está sin probar.
	if !slices.Contains([]string{"paper", "purpur", "fabric"}, c.Kind) {
		return nil, errors.New("mcserv solo pone Geyser en servidores Paper, Purpur y Fabric")
	}
	t, err := targetOf(d, c)
	if err != nil {
		return nil, err
	}
	have, err := identify(ctx, d, c)
	if err != nil {
		return nil, err
	}
	var plan []change
	add := func(v mrVersion, update bool) error {
		for _, m := range have {
			if m.v.ProjectID != v.ProjectID {
				continue
			}
			if !m.on() {
				return fmt.Errorf("%s está desactivado: actívalo en la lista", m.file)
			}
			if update && m.v.ID != v.ID {
				plan = append(plan, change{v: v, old: m.file})
			}
			return nil
		}
		plan = append(plan, change{v: v})
		return nil
	}
	g, ok, err := latest(ctx, t, geyserID)
	if err != nil {
		return nil, err
	}
	// Las anteriores no admiten la conexión de las apps de Bedrock actuales ni las variables que usa geyserEnv.
	if num, _, _ := strings.Cut(g.VersionNumber, "-"); !ok || before(num, "2.12.1") {
		return nil, fmt.Errorf("no hay un Geyser para Minecraft %s y este tipo de servidor que admita las apps de Bedrock actuales: prueba con Paper o con una versión de Minecraft más nueva", t.game)
	}
	if err := add(g, true); err != nil {
		return nil, err
	}
	if c.ModsDir() == "plugins" {
		ch, need, err := floodgatePlugin(ctx, filepath.Join(d, "plugins"))
		if err != nil {
			return nil, err
		}
		if need {
			plan = append(plan, ch)
		}
		// Geyser habla el Minecraft más nuevo de los que admite; ViaVersion traduce si este servidor es anterior
		if slices.ContainsFunc(g.GameVersions, func(v string) bool { return before(t.game, v) }) {
			via, ok, err := latest(ctx, t, viaVersionID)
			if err == nil && !ok {
				err = fmt.Errorf("no hay ViaVersion para Minecraft %s, y Geyser lo necesita", t.game)
			}
			if err == nil {
				err = add(via, false)
			}
			if err != nil {
				return nil, err
			}
		}
	} else {
		f, ok, err := latest(ctx, t, floodgateID)
		if err == nil && !ok {
			err = fmt.Errorf("no hay Floodgate para Minecraft %s", t.game)
		}
		if err == nil {
			err = add(f, true)
		}
		if err != nil {
			return nil, err
		}
	}
	msg := "Geyser ya está al día"
	if len(plan) > 0 {
		if plan, err = resolve(ctx, t, plan, have); err != nil {
			return nil, err
		}
		names := strings.Join(planNames(ctx, plan), ", ")
		if err := applyMods(ctx, d, c, plan, "poner o actualizar "+names, progress); err != nil {
			return nil, err
		}
		msg = "Puesto: " + names
	}
	if c, err = tryCfg(d); err != nil || c.Geyser > 0 { // se relee: pudo cambiar durante la descarga
		return []string{msg}, err
	}
	used := usedPorts()
	for c.Geyser = 19132; used[c.Geyser] || !portFree(c.Geyser); c.Geyser++ {
		if c.Geyser == 65535 {
			return nil, errors.New("no hay ningún puerto libre para Bedrock")
		}
	}
	return []string{msg + ". Puerto para Bedrock: " + strconv.Itoa(c.Geyser)}, writeCfg(d, c)
}

// geyserEnv configura Geyser por su entorno, sin tocar su config.yml.
func geyserEnv(d string, c Config) error {
	port := geyserPort(d, c)
	if port == 0 {
		return nil
	}
	if !portFree(port) {
		return fmt.Errorf("el puerto %d, el de los jugadores de Bedrock, está ocupado: apaga lo que lo usa o cámbialo en Ajustes", port)
	}
	return errors.Join(os.Setenv("GEYSER_BEDROCK_PORT", strconv.Itoa(port)), os.Setenv("GEYSER_JAVA_AUTH_TYPE", "floodgate"))
}
