# McServ

McServ es una aplicación para crear y administrar servidores de **Minecraft Java y Bedrock** desde una interfaz web local y, cuando corresponda, desde la terminal.

El proyecto está en desarrollo. La versión para Windows es experimental.

## Funciones

- Detectar los Java instalados, instalar el que pide cada versión de Minecraft (Eclipse Temurin) y elegir uno por servidor.
- Crear servidores Vanilla, con plugins (Paper, Purpur) y con mods (Fabric, Quilt, Forge, NeoForge).
- Crear servidores Bedrock (móvil, consola y Windows) con el servidor oficial de Mojang y actualizarlos.
- Dejar entrar a jugadores de Bedrock en un servidor Java (Paper, Purpur o Fabric) con Geyser y Floodgate.
- Instalar mods y plugins publicados en GitHub Releases, con comprobación SHA-256.
- Elegir la versión de Minecraft, la memoria RAM y el puerto.
- Cambiar las opciones de `server.properties` (dificultad, mensaje, icono, distancias…) desde la interfaz, mostrando las de cada versión.
- Administrar la whitelist, los administradores y los jugadores e IP bloqueados, y expulsar jugadores.
- Reducir lo que gasta el servidor mientras juegas en el mismo PC, y apagarlo solo cuando se queda vacío.
- Iniciar, detener, reiniciar y consultar servidores.
- Importar mundos desde una carpeta, un archivo `.zip` o un `.mcworld`.
- Exportar servidores a `.zip`, seleccionando qué contenido incluir, y volver a importarlos.
- Buscar mods y plugins en Modrinth, instalarlos con sus dependencias, actualizarlos, desactivarlos y volver a una copia anterior. También se pueden añadir archivos `.jar` propios.
- Crear un servidor desde un modpack `.mrpack` de Modrinth y exportar los mods de un servidor como `.mrpack`.
- Crear invitaciones para que otras personas puedan encender un servidor.
- Copiar el mundo cada cierto tiempo, también con el servidor encendido, y volver a una copia anterior.
- Consultar jugadores y guardar copias de sus datos de inventario al entrar, salir o morir.
- Restaurar una copia del inventario de un jugador desconectado.
- Encender y apagar varios servidores a la vez.
- Consultar el uso de RAM y CPU y el estado de los servidores.
- Consultar la consola con un consumo de recursos reducido.

## Descargas

Descarga los archivos preparados desde la sección **Releases**:

[Ver versiones y descargas de McServ](https://github.com/Migro002/McServ/releases)

En cada versión encontrarás los paquetes disponibles para cada sistema operativo. Descarga el archivo correspondiente a tu sistema.

### Linux

1. Descarga el archivo que termina en `-linux.tar.gz` desde la publicación correspondiente.
2. Extrae el archivo.
3. Abre una terminal dentro de la carpeta extraída.
4. Ejecuta:

   ```bash
   chmod +x ./mcserv
   ./mcserv
   ```

### Windows (experimental)

1. Descarga el archivo que termina en `-windows.zip` desde la publicación correspondiente.
2. Extrae el ZIP.
3. Ejecuta `mcserv-cli.exe`.
4. No cierres la ventana mientras estés usando McServ.

La versión de Windows es experimental; pueden existir errores o diferencias respecto a Linux.

## Requisitos

- Para servidores Java, un Java compatible con la versión de Minecraft que quieras ejecutar. Bedrock no lo necesita, pero solo funciona en Linux y Windows de 64 bits (x86). Si no lo tienes, McServ puede instalarlo desde la sección **Java**.
- Conexión a Internet para descargar los archivos del servidor al crearlo y para instalar Java.
- En Linux, `xdg-open` es opcional y permite que McServ abra automáticamente la interfaz en el navegador.
- Para compilar desde el código fuente: Go 1.21 o posterior.

La versión de Java necesaria depende de la versión de Minecraft. Minecraft 26.1 o posterior necesita Java 25; de 1.20.5 a 1.21.11, Java 21; de 1.17 a 1.20.4, Java 17; las anteriores, Java 8.

## Compilar desde el código fuente

Clona este repositorio:

```bash
git clone https://github.com/Migro002/McServ.git
cd McServ
```

Compila en Linux:

```bash
go build -o mcserv .
```

Ejecuta:

```bash
./mcserv
```

También puedes iniciar la interfaz con:

```bash
./mcserv ui
```

La interfaz principal se sirve localmente en:

- Administración: `http://127.0.0.1:7878`
- Página de invitados: puerto `7879`

El repositorio contiene el código fuente. Los paquetes listos para ejecutar se publican en **Releases**.

## Uso desde la terminal

Crear un servidor Vanilla:

```bash
./mcserv create supervivencia -kind vanilla -version latest -ram 2G -port 25565 -eula
```

Crear un servidor Paper:

```bash
./mcserv create plugins -kind paper -version latest -ram 4G -port 25566 -eula
```

Crear un servidor Fabric (o `quilt`, `forge`, `neoforge`; y `purpur` en vez de `paper`):

```bash
./mcserv create mods -kind fabric -version latest -ram 4G -port 25567 -eula
```

Crear un servidor Bedrock (siempre la última versión) y actualizarlo cuando salga otra:

```bash
./mcserv create bedrock -kind bedrock -port 19132 -eula
./mcserv update bedrock
```

Listar servidores:

```bash
./mcserv list
```

Ver la versión de McServ (también aparece en la interfaz, junto al nombre):

```bash
./mcserv version
```

Iniciar, detener y reiniciar:

```bash
./mcserv start supervivencia
./mcserv stop supervivencia
./mcserv restart supervivencia
```

Cambiar RAM o puerto:

```bash
./mcserv set supervivencia -ram 4G -port 25568
```

Activar «Juego en este PC» y apagarlo tras 15 minutos sin jugadores (esto último, con McServ abierto):

```bash
./mcserv set supervivencia -gaming -idle-stop 15
```

Importar un mundo desde una carpeta o ZIP:

```bash
./mcserv import supervivencia /ruta/al/mundo
./mcserv import supervivencia /ruta/al/mundo.zip
```

Copiar el mundo cada 6 horas y guardar las 5 últimas copias (con McServ abierto), hacer una copia ahora y restaurar una con el servidor apagado:

```bash
./mcserv set supervivencia -copy-every 6 -copy-keep 5
./mcserv backup supervivencia
./mcserv restore supervivencia 20260115-183000.zip
```

Para consultar los parámetros disponibles, ejecuta `./mcserv` con un comando incompleto o inválido.

## Datos y configuración

Por defecto, McServ guarda sus datos en:

```text
~/.local/share/mcserv/
```

Si defines `XDG_DATA_HOME`, utiliza:

```text
$XDG_DATA_HOME/mcserv/
```

Cada servidor tiene su propia carpeta dentro de esa ubicación. Allí se guardan el mundo, la configuración, el archivo del servidor y los registros.

**No publiques tu carpeta de datos en GitHub.** Puede contener mundos, inventarios, registros, invitaciones y configuraciones personales. El repositorio debe contener únicamente el código fuente y los archivos necesarios para desarrollar el proyecto.

## Seguridad y copias de seguridad

- Antes de actualizar una versión beta, haz una copia de tus mundos y servidores.
- Los servidores nuevos copian su mundo cada 6 horas y guardan 5 copias en la carpeta `copias`. En los que ya tenías, actívalo en la pestaña **Copias**. Solo se copia con McServ abierto y si el mundo ha cambiado.
- Esas copias no incluyen los ajustes, los plugins, los mods ni los mundos añadidos por plugins, y están en el mismo disco que el servidor: guarda alguna en otro sitio. En Bedrock encendido pueden faltar los últimos segundos de juego.
- En Windows, detén los servidores antes de apagar el PC para evitar perder progreso.
- Al exportar sin credenciales, McServ solo puede ocultar las credenciales cuyos nombres reconoce. Revisa el ZIP antes de compartirlo.
- `latest.out` empieza de cero en cada encendido; el registro anterior queda en `previous.out`.
- La interfaz de administración escucha en `127.0.0.1:7878` y utiliza un token para proteger sus llamadas locales.
- La página de invitados escucha en el puerto `7879`. Quien tenga un código de invitación válido puede consultar el estado y encender el servidor asociado; no recibe acceso a la consola de administración.
- Si habilitas el modo offline (`-offline`), el servidor no verifica las cuentas oficiales de Minecraft. Cualquier persona puede intentar entrar usando cualquier nombre. Úsalo solo si comprendes las consecuencias.
- No publiques archivos `*.dat`, mundos, `latest.out`, `previous.out`, `players.json`, `invites.json`, `mcserv.pid` ni configuraciones privadas.
- No abras puertos del router ni expongas el servicio a Internet sin revisar primero tu configuración de red y seguridad.

## Aceptación del EULA

Al crear un servidor, la opción `-eula` escribe `eula=true`. Úsala únicamente si has leído y aceptas el [Minecraft End User License Agreement](https://www.minecraft.net/eula).

## Desarrollo y pruebas

Ejecutar las pruebas:

```bash
go test ./...
```

Comprobar formato:

```bash
gofmt -w *.go
```

Comprobar estáticamente:

```bash
go vet ./...
```

## Publicar una versión

1. Cambia `appVersion` en `main.go`. Es la misma que la etiqueta de GitHub, por ejemplo `v0.2.0-beta.3`.
2. Ejecuta `sh publicar.sh` en Linux (necesita Go y `zip`). Prueba el código y deja los paquetes en `dist/<versión>/`.
3. Crea la publicación en GitHub con esa etiqueta y adjunta los paquetes.

## Licencia

Este proyecto se distribuye bajo la licencia [MIT](LICENSE). Los iconos son de [Lucide](https://lucide.dev), con su propia [licencia](LICENSE-lucide.txt).

## Aviso

McServ no es un producto oficial de Mojang ni de Microsoft. Minecraft es una marca de Mojang/Microsoft.
