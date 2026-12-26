package main

import (
	_ "embed"
	"path/filepath"
)

// El mismo filtro que Mojang pide poner a mano contra Log4Shell (CVE-2021-44228) en servidores viejos:
// https://www.minecraft.net/en-us/article/important-message--security-vulnerability-java-edition
//
//go:embed log4j2.xml
var log4jXML []byte

const log4jFile = "mcserv-log4j2.xml"

// log4jArgs deja listo el arreglo y devuelve las opciones de java. La primera cubre 1.17 y 1.18; las
// anteriores no la entienden y necesitan el archivo. Las nuevas, ya corregidas, la ignoran.
func log4jArgs(d string, c Config) ([]string, error) {
	args := []string{"-Dlog4j2.formatMsgNoLookups=true"}
	// Paper y Purpur corrigieron sus propias builds y usan otra configuración de registro.
	if need := requiredJava(mcVersion(d, c)); c.ModsDir() == "plugins" || need > 8 { // 0 = versión desconocida: se protege igual
		return args, nil
	}
	return append(args, "-Dlog4j.configurationFile="+log4jFile), writeAtomic(filepath.Join(d, log4jFile), log4jXML, 0o644)
}
