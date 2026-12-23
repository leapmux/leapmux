---
title: "Acceder a un servicio de otra máquina"
description: "Abra una base de datos, un servidor de desarrollo o SSH de otra máquina en un puerto de su propio equipo, con LeapMux Desktop o el comando leapmux tunnel."
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

Un túnel hace que un puerto de otra máquina esté disponible en su propio equipo. Úselo para conectar un cliente de base de datos, un script o `ssh` a un servicio al que solo la otra máquina puede acceder. El tráfico pasa por LeapMux con cifrado de extremo a extremo, por lo que no necesita abrir ningún puerto en la otra máquina.

Para ver una página web de otra máquina, no necesita un túnel. Abra una [pestaña de navegador](/docs/workspace/browser/) en esa máquina y escriba el puerto en el campo de dirección, por ejemplo, `5173`.

## Elegir un método {#choose-a-way}

| Qué quiere hacer | Qué debe usar |
| --- | --- |
| Hacer clic en lugar de escribir un comando | [**Add Tunnel…** en LeapMux Desktop](#in-leapmux-desktop) |
| Abrir un puerto desde un shell o un script en su equipo | [`leapmux tunnel forward`](#from-a-shell) |
| Usar `ssh` con una máquina detrás de un firewall | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| Dar a un agente un puerto de otra máquina | [Los mismos comandos en una pestaña](#from-a-tab-in-leapmux) |

En un navegador web, el menú no incluye **Add Tunnel…**, porque una página web no puede abrir un puerto en su equipo. En ese caso, use el comando.

## En LeapMux Desktop {#in-leapmux-desktop}

1. En la sección **Workers** de la barra lateral izquierda, haga clic con el botón derecho en la máquina y seleccione **Add Tunnel…**.
2. Deje seleccionada la opción **Port forwarding**.
3. Escriba el puerto del servicio en **Target port**, por ejemplo, `5432`.
4. Deje `127.0.0.1` en **Target address** si el servicio se ejecuta en esa máquina. Para un servicio en otro equipo de la red de esa máquina, escriba la dirección de ese equipo.
5. Haga clic en **Create**. El túnel aparece debajo de la máquina, por ejemplo, `127.0.0.1:5432 → 127.0.0.1:5432`.
6. Conecte su programa a `127.0.0.1:5432` en su propio equipo.

Si su equipo ya usa este puerto, escriba uno libre en **Bind port**. **Bind address** acepta solo su propio equipo, porque un túnel no tiene contraseña. Para abrir el puerto a su red, use el [comando](#from-a-shell).

Para finalizar el túnel, haga clic en él con el botón derecho y seleccione **Delete…**. En el menú de la máquina, **Delete All Desktop Tunnels…** los finaliza todos. También finalizan cuando usted cierra la sesión o sale de LeapMux Desktop.

La lista puede contener un túnel que usted no añadió. En una [pestaña de navegador](/docs/workspace/browser/), **Open in System Browser** añade uno para mostrar una página `localhost` de otra máquina. Permanece hasta que usted lo elimine.

### Acceder a toda una red con SOCKS5 {#reach-a-whole-network-with-socks5}

Seleccione **SOCKS5** para acceder con un solo túnel a muchas direcciones de la red de la máquina. LeapMux abre un proxy SOCKS5 en `127.0.0.1:1080`. Configure este proxy en su programa, por ejemplo:

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## Desde un shell {#from-a-shell}

Necesita el comando `leapmux` en su equipo y debe haber iniciado sesión. Consulte [Usar la línea de comandos](/docs/cli/cli-guide/). Sustituya `db-box` por el nombre de su máquina:

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

Las tres partes son el puerto en su equipo, la dirección a la que se conecta la máquina y el puerto de esa dirección. El túnel permanece abierto hasta que usted presione `Ctrl+C`. Con `0` como primer puerto, LeapMux elige un puerto libre y lo muestra.

Para una máquina de su configuración SSH, use `--ssh <host>` en lugar de `--worker`.

El puerto está abierto solo para los programas de su equipo. Para abrirlo a toda su red, escriba una dirección delante, por ejemplo, `0.0.0.0:8080:127.0.0.1:3000`. El túnel no tiene contraseña, por lo que cualquier usuario de la red podrá usar el servicio.

### Usar SSH a través de LeapMux {#use-ssh-through-leapmux}

`leapmux tunnel connect` conecta un programa directamente a un puerto, sin un puerto en su equipo. Este comando inicia sesión en el servidor SSH de `build-box`, aunque usted no pueda acceder directamente a esa máquina:

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

En este ejemplo, `127.0.0.1` es la propia máquina, porque `build-box` abre la conexión.

## Desde una pestaña de LeapMux {#from-a-tab-in-leapmux}

Un agente o un script en una pestaña puede ejecutar los mismos comandos. En ese caso, el puerto se abre en la máquina que ejecuta la pestaña, no en su propio equipo. Para obtener un puerto en su propio equipo, ejecute el comando en un shell fuera de LeapMux.

- Solo los programas de esa máquina pueden usar el puerto. LeapMux rechaza una dirección como `0.0.0.0`.
- Sin `--worker`, el túnel llega a la máquina de la pestaña.
- El túnel finaliza cuando termina el comando o se cierra la pestaña.

La sección **Workers** muestra el túnel debajo de la máquina a la que da acceso. Para finalizarlo desde allí, haga clic en él con el botón derecho y seleccione **Stop…**.

## Si algo sale mal {#if-something-goes-wrong}

- **LeapMux no puede abrir el puerto:** Otro programa de su equipo lo usa. Elija otro **Bind port** u otro primer número en el comando.
- **El túnel se abre, pero su programa no recibe respuesta:** El servicio no se está ejecutando o usa otra dirección. Compruébelo en una terminal de esa máquina.
- **“Stopped. Worker key changed.”:** Haga clic en **Verify Worker Key** y [compruebe la clave de la máquina](/docs/machines/workers/#when-the-key-of-a-machine-changed) antes de aceptarla.

## Páginas relacionadas {#related}

- [Añadir una máquina por SSH](/docs/machines/ssh-hosts/): conecte primero la otra máquina.
- [Comandos para túneles](/docs/reference/commands/workers-and-events/#leapmux-tunnel): todas las opciones.
- [Criptografía](/docs/security/cryptography/): cómo comprueba un túnel la clave de la otra máquina.
