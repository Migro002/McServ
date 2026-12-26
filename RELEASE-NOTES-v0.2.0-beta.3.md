# McServ v0.2.0 Beta 3

Versión de prueba. Haz una copia de tus mundos antes de actualizar.

## Novedades
- **Más tipos de servidor:** Purpur, Quilt, Forge, NeoForge y Bedrock. Al crear uno se elige primero la edición, Java o Bedrock.
- **Bedrock:** para jugar desde móvil, consola o Minecraft para Windows, con el servidor oficial de Mojang y sin Java. Incluye importar mundos `.mcworld` y actualizarlo con copia previa.
- **Bedrock y Java juntos:** en un servidor Paper, Purpur o Fabric, «Permitir jugadores de Bedrock» instala Geyser y Floodgate. Entran sin tener Minecraft Java.
- **Mods y plugins:** busca en Modrinth, instala con lo que cada uno necesite, actualiza, activa, desactiva y vuelve a copias anteriores. Cada descarga se comprueba con su huella.
- **Mods de GitHub:** pega la dirección del proyecto y elige el archivo.
- **Archivos a mano:** al añadir un `.jar` se instala también lo que pida, como Fabric API, y se avisa si no es para tu servidor.
- **Modpacks:** crea un servidor desde un `.mrpack` y exporta los mods del tuyo para que tus amigos instalen los mismos.
- **Ajustes desde la app:** dificultad, modo de juego, mensaje, icono, distancias y el resto de `server.properties`.
- **Jugadores:** whitelist, administradores, expulsar y bloquear, con el servidor encendido o apagado.
- **Al crear un servidor:** semilla, tipo de mundo, estructuras y hardcore.
- **Botón «Reiniciar»**, y en la terminal `mcserv restart <nombre>`.
- **«Juego en este PC»:** el servidor gasta menos mientras juegas. También puede apagarse solo tras los minutos sin nadie que elijas, mientras mcserv esté abierto.

## Arreglos
- Al exportar sin credenciales, ahora también se vacían las contraseñas de los archivos JSON escritos en una sola línea. **Si compartiste una exportación hecha con una versión anterior, revísala.**
- En Minecraft 26.4 no se reconocía quién entraba, salía o moría, así que no se guardaban copias de su inventario.
- Un jugador ya no puede bloquear «Detener» escribiendo en el chat.
- «Restaurar» sabe si el jugador está dentro aunque entrara con mcserv cerrado.
- Si se corta la creación de un servidor, no queda a medias. Una descarga parada durante un minuto se cancela con un aviso.
- El puerto y el modo no premium cambiados a mano en `server.properties` se tienen en cuenta.
- Las licencias están ahora dentro del programa, en «Licencias», y no en un archivo aparte.

## Instalación
- **Linux:** descomprime `mcserv-v0.2.0-beta.3-linux.tar.gz` y ejecuta `./mcserv`.
- **Windows (experimental):** descomprime `mcserv-v0.2.0-beta.3-windows.zip` y abre `mcserv-cli.exe`. No cierres la ventana mientras uses mcserv.

Si ya tenías mcserv abierto, ciérralo antes de reemplazarlo. Tus servidores se conservan.

## A tener en cuenta
- Un servidor Bedrock y uno Java no comparten jugadores ni mundos. Para jugar juntos, usa un servidor Java con Geyser.
- Geyser necesita Paper o Purpur 1.20.5 o posterior, o Fabric con una versión muy reciente de Minecraft. No todas valen: mcserv te avisa.
- Con Geyser, los nombres de Bedrock llevan un punto delante (`.Ana`). Para añadir a alguien a la whitelist, tiene que intentar entrar antes una vez.
- Geyser gasta RAM: si el servidor va justo, súbela en Ajustes.
- Bedrock solo funciona en Linux y Windows de 64 bits (x86).
- Si Bedrock se queda en «Localizando servidor», mira la ayuda de «Invitar»: suele ser el firewall del PC.
- Las apps de Bedrock se actualizan solas: si tus amigos dejan de poder entrar, actualiza el servidor.
- Un servidor Bedrock nuevo solo deja entrar a quien esté en su lista de permitidos: añádete en «Jugadores». En no premium, Bedrock no admite esa lista.
- Para hacer operador a alguien en Bedrock, esa persona tiene que haber entrado antes una vez con su cuenta y con mcserv abierto.
- En Bedrock no hay jugadores bloqueados ni copias del inventario, y mcserv no instala complementos.
- Para que entren a Bedrock desde internet, abre su puerto en TCP y en UDP y pon tu IP pública en Ajustes.
- Los mods y plugins son programas de terceros que se ejecutan en tu equipo: instala los que conozcas.
- Forge, NeoForge y Quilt tardan más en crearse y necesitan que el Java del servidor esté ya instalado (sección Java).
- En las versiones más nuevas de Minecraft, NeoForge solo tiene betas: mcserv usa la más reciente si no hay otra.
- NeoForge para Minecraft 1.20.1 no se admite: usa Forge.
- Algunos modpacks marcan para servidor mods que solo sirven en el cliente, y el servidor no arranca. Mira en la consola qué mod falla y desactívalo en «Mods y plugins».
- El `.mrpack` exportado lleva los mods del servidor. Los que cada jugador use solo en su Minecraft, como los de gráficos, no están en él.
- El historial guarda los .jar, no las configuraciones, los datos de los plugins ni el mundo.
- Para actualizar, desactivar o restaurar mods, el servidor debe estar apagado.
- Desde Minecraft 26.3, los servidores nuevos traen la whitelist activada: añádete en «Jugadores» o desactívala allí.
- En no premium, la whitelist protege poco: cualquiera puede usar un nombre permitido.
- En no premium y con el servidor encendido, no siempre se puede bloquear o hacer administrador a quien no ha entrado nunca: mcserv te avisa.
- Si escribes `whitelist on` u `off` en la consola, Minecraft deshace los ajustes guardados sin reiniciar: usa el interruptor de «Jugadores».
- En Windows, apaga los servidores antes de apagar el PC para no perder progreso.
- Al exportar sin credenciales solo se ocultan las que tienen nombres reconocibles: revisa el archivo antes de compartirlo.

mcserv no es un producto oficial de Mojang ni de Microsoft.
