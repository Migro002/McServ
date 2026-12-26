# McServ v0.2.0 Beta 2

Versión de prueba. Haz una copia de tus mundos antes de actualizar.

## Novedades
- Sección «Java»: detecta los Java que tienes, instala el que pide cada versión de Minecraft y lo mantiene al día. No toca los que instalaste tú.
- Asistente inicial que comprueba si falta Java.
- La versión de mcserv se ve en el panel y con `mcserv version`.

## Arreglos
- Protección contra el fallo de seguridad de Log4j en servidores antiguos. **Reinicia tus servidores después de actualizar para que se aplique.**
- Al importar un mundo de Paper vienen también su Nether y su End, y la copia del mundo anterior los conserva.
- Importar una carpeta que contiene al propio servidor ya no llena el disco.
- En Windows, si falla la creación de un servidor, puedes volver a usar el mismo nombre.
- Al exportar sin credenciales se borran también las contraseñas y claves que son solo números.
- Las copias de inventario funcionan en servidores con corchetes en el nombre.

## Instalación
- **Linux:** descomprime `mcserv-v0.2.0-beta.2-linux.tar.gz` y ejecuta `./mcserv`.
- **Windows (experimental):** descomprime `mcserv-v0.2.0-beta.2-windows.zip` y abre `mcserv-cli.exe`. No cierres la ventana mientras uses mcserv.

Si ya tenías mcserv abierto, ciérralo antes de reemplazarlo. Tus servidores se conservan.

## Fallos conocidos
- Un jugador puede bloquear el botón «Detener» escribiendo cierto texto en el chat.
- «Restaurar» puede decir que funcionó sin hacerlo si el jugador entró con mcserv cerrado.
- Si se corta la descarga al crear un servidor, puede quedar a medias.
- Si cambias el puerto a mano en `server.properties`, mcserv no lo tiene en cuenta: cámbialo en Ajustes.

## A tener en cuenta
- En Windows, apaga los servidores antes de apagar el PC para no perder progreso.
- Al exportar sin credenciales solo se ocultan las que tienen nombres reconocibles: revisa el .zip antes de compartirlo.

mcserv no es un producto oficial de Mojang ni de Microsoft.
