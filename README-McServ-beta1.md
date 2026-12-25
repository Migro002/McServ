# McServ

McServ es una aplicación para crear y administrar servidores de **Minecraft Java** desde una interfaz web local y, cuando corresponda, desde la terminal.

El proyecto está en desarrollo. La versión para Windows es experimental.

## Funciones

- Crear servidores Vanilla, Paper (plugins) y Fabric (mods).
- Elegir la versión de Minecraft, la memoria RAM y el puerto.
- Iniciar, detener y consultar servidores.
- Importar mundos desde una carpeta o un archivo `.zip`.
- Exportar servidores a `.zip`, seleccionando qué contenido incluir, y volver a importarlos.
- Administrar archivos `.jar` de mods y plugins desde la interfaz.
- Crear invitaciones para que otras personas puedan encender un servidor.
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

1. Descarga `mcserv-beta1-linux.tar.gz` desde la publicación correspondiente.
2. Extrae el archivo.
3. Abre una terminal dentro de la carpeta extraída.
4. Ejecuta:

   ```bash
   chmod +x ./mcserv
   ./mcserv
   ```

### Windows (experimental)

1. Descarga `mcserv-beta1-windows.zip` desde la publicación correspondiente.
2. Extrae el ZIP.
3. Ejecuta `mcserv-cli.exe`.
4. No cierres la ventana mientras estés usando McServ.

La versión de Windows es experimental; pueden existir errores o diferencias respecto a Linux.

## Requisitos

- Java compatible con la versión de Minecraft que quieras ejecutar.
- Conexión a Internet para descargar los archivos del servidor al crearlo.
- En Linux, `xdg-open` es opcional y permite que McServ abra automáticamente la interfaz en el navegador.
- Para compilar desde el código fuente: Go 1.21 o posterior.

La versión de Java necesaria depende de la versión de Minecraft. Para Minecraft 26.1 o posterior, las notas de esta versión indican que se necesita Java 25.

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

## Licencia

Este proyecto se distribuye bajo la licencia [MIT](LICENSE).

## Aviso

McServ no es un producto oficial de Mojang ni de Microsoft. Minecraft es una marca de Mojang/Microsoft.
