# mcserv

**mcserv** es una herramienta para Linux que permite crear y administrar servidores de Minecraft Java desde una interfaz web local o desde la terminal.

## Funciones

- Crear servidores **Vanilla**, **Paper** (plugins) y **Fabric** (mods).
- Elegir versión de Minecraft, memoria RAM y puerto.
- Iniciar, detener y listar servidores.
- Importar mundos desde una carpeta o un archivo `.zip`.
- Administrar mods/plugins `.jar` desde la interfaz.
- Crear invitaciones para que otras personas puedan encender un servidor.
- Detectar jugadores y guardar copias de sus datos de inventario al entrar, salir o morir.
- Restaurar una copia del inventario de un jugador desconectado.

## Requisitos

- Linux.
- Go 1.21 o posterior para compilar desde el código fuente.
- Java compatible con la versión de Minecraft que vayas a ejecutar.
- Conexión a Internet para descargar los archivos del servidor al crearlo.
- `xdg-open` para que la interfaz abra automáticamente el navegador (opcional).

> La versión de Java necesaria depende de la versión de Minecraft. Instala una versión de Java compatible con la versión del servidor que elijas.

## Descargar y compilar

Clona el repositorio y entra en la carpeta:

```bash
git clone https://github.com/USUARIO/mcserv.git
cd mcserv
```

Compila:

```bash
go build -o mcserv .
```

Ejecuta la interfaz:

```bash
./mcserv
```

También puedes abrirla con:

```bash
./mcserv ui
```

La interfaz principal se sirve en:

- http://127.0.0.1:7878

La página de invitados utiliza el puerto `7879`.

## Uso desde la terminal

Crear un servidor Vanilla:

```bash
./mcserv create supervivencia -kind vanilla -version latest -ram 2G -port 25565 -eula
```

Crear un servidor Paper:

```bash
./mcserv create plugins -kind paper -version latest -ram 4G -port 25566 -eula
```

Crear un servidor Fabric:

```bash
./mcserv create mods -kind fabric -version latest -ram 4G -port 25567 -eula
```

Listar servidores:

```bash
./mcserv list
```

Iniciar y detener:

```bash
./mcserv start supervivencia
./mcserv stop supervivencia
```

Cambiar RAM o puerto:

```bash
./mcserv set supervivencia -ram 4G -port 25568
```

Importar un mundo desde una carpeta o ZIP:

```bash
./mcserv import supervivencia /ruta/al/mundo
./mcserv import supervivencia /ruta/al/mundo.zip
```

Para consultar todos los parámetros, ejecuta `./mcserv` con un comando incompleto o inválido.

## Datos y configuración

Por defecto, mcserv guarda sus datos en:

```text
~/.local/share/mcserv/
```

Si defines `XDG_DATA_HOME`, los guarda en:

```text
$XDG_DATA_HOME/mcserv/
```

Cada servidor tiene su propia carpeta dentro de esa ubicación. Ahí se guardan el mundo, la configuración, el archivo del servidor y los registros.

**No subas a GitHub esa carpeta de datos.** Puede contener mundos, inventarios, registros, invitaciones y configuraciones personales. Este repositorio contiene únicamente el código fuente.

## Aceptación del EULA

Al crear un servidor, la opción `-eula` escribe `eula=true`. Úsala únicamente si has leído y aceptas el [Minecraft End User License Agreement](https://aka.ms/MinecraftEULA).

## Seguridad

- La interfaz de administración escucha en `127.0.0.1:7878` y utiliza un token para proteger sus llamadas locales.
- La página de invitados escucha en el puerto `7879`. Quien tenga un código de invitación válido puede consultar el estado y encender el servidor asociado; no recibe acceso a la consola de administración.
- Si habilitas el modo offline (`-offline`), el servidor no verifica las cuentas oficiales de Minecraft. Cualquier persona puede intentar entrar usando cualquier nombre. Úsalo solo si comprendes las consecuencias.
- No publiques archivos `*.dat`, mundos, `latest.out`, `players.json`, `invites.json`, `mcserv.pid` ni configuraciones privadas.
- No abras puertos de tu router ni expongas el servicio a Internet sin revisar primero tu configuración de red y seguridad.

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

## Estado del proyecto

Este repositorio publica el código fuente y los recursos web embebidos. No incluye binarios compilados, archivos `.jar` de Minecraft, mundos ni datos de servidores.

## Licencia

No se ha incluido una licencia. Mientras no se añada una, no debe asumirse que el código puede reutilizarse, modificarse o redistribuirse libremente. El autor del proyecto debe elegir y añadir una licencia si desea conceder esos permisos.
