---
title: "Usar un teléfono u otro equipo"
description: "Abra el LeapMux que se ejecuta en su equipo desde un teléfono, una tableta o un segundo equipo, a través de su red doméstica o de una VPN privada."
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

Abra el LeapMux que se ejecuta en su equipo desde un teléfono, una tableta o un segundo equipo. Verá los mismos espacios de trabajo y podrá responder a un agente desde allí.

Estos pasos son para LeapMux en su propio equipo: LeapMux Desktop en modo Solo o `leapmux up`. Si ya usa un Hub en un servidor, abra la dirección de ese Hub en el navegador del otro dispositivo e inicie sesión.

Si `leapmux up` se ejecuta en un servidor, puede abrirlo desde su propio equipo sin una dirección adicional. Ejecute `ssh -L 4327:127.0.0.1:4327 <user>@<server>` en su propio equipo y abra en él `http://127.0.0.1:4327`.

{{< video-clip src="phone-agent" alt="Demostración animada de LeapMux en el navegador de un teléfono: un agente pregunta qué estrategia de jitter debe usar, el usuario responde con dos toques, y el agente edita el código, compila el módulo y termina su respuesta con un diagrama del backoff" caption="Responda a la pregunta de un agente en un teléfono y siga su trabajo." >}}

## Antes de empezar {#before-you-start}

- LeapMux sigue en marcha en su equipo, y el equipo no está suspendido. Consulte [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/).
- Ambos dispositivos están en la misma red. Puede ser su red doméstica o una VPN privada, como Tailscale o WireGuard. Con una VPN, el otro dispositivo puede estar en cualquier lugar.

{{< callout type="warning" >}}
Cualquier usuario que inicie sesión en esta dirección puede ejecutar comandos en su equipo. La dirección usa HTTP normal, que no cifra su contraseña cuando inicia sesión. Haga esto solo en una red en la que confíe. En cualquier otra red, use una VPN privada o [HTTPS](#use-https).
{{< /callout >}}

## Hacer que LeapMux sea accesible {#make-leapmux-reachable}

Siga estos pasos en el equipo que ejecuta LeapMux.

1. Abra **Preferences → Administration → Network Access**. En un navegador web, haga clic primero en **Unlock Administration…** si aparece, y escriba su contraseña.
2. En **Additional addresses**, haga clic en **+ Add Address**.
3. En la fila nueva, abra el menú **All interfaces** y seleccione una dirección de su equipo:
   - Para su red doméstica, seleccione la dirección de su Wi-Fi o Ethernet, por ejemplo, `192.168.1.20`.
   - Para una VPN, seleccione la dirección de la VPN, por ejemplo, `100.101.102.103` para Tailscale. En ese caso, solo los dispositivos de la VPN pueden acceder a LeapMux.
4. Conserve el puerto `4327`.
5. Si el panel muestra **Sign-in password for the “solo” account**, escriba dos veces una contraseña nueva.
6. Haga clic en **Apply**. La dirección aparece en **TCP listeners**.

**All interfaces** permite acceder a LeapMux desde todas las redes a las que se conecta el equipo. No lo seleccione en un equipo portátil que usted lleve a otros lugares.

Todos los navegadores web piden esta contraseña, incluso los del propio equipo. Solo la ventana de LeapMux Desktop no la pide.

## Abrir LeapMux en el otro dispositivo {#open-leapmux-on-the-other-device}

1. Abra el navegador del teléfono y escriba la dirección completa, por ejemplo, `http://192.168.1.20:4327`. Escriba también `http://`, porque muchos navegadores prueban primero HTTPS.
2. Inicie sesión con el nombre de usuario `solo` y su contraseña.

Verá sus espacios de trabajo. Una pestaña nueva, un mensaje o un cambio en la disposición aparece de inmediato en ambos dispositivos.

En un segundo equipo, use la misma dirección en un navegador web. También puede usar LeapMux Desktop: en la pantalla de inicio, seleccione **Distributed**, escriba la dirección en **Hub URL** y haga clic en **Connect**. Después, inicie sesión con su navegador.

## Qué cambia en un teléfono {#what-is-different-on-a-phone}

LeapMux usa la disposición para teléfonos cuando la ventana tiene menos de 768 píxeles de ancho. La mayoría de las tabletas muestran la disposición normal.

- **Un solo tile a la vez:** Las divisiones, las cuadrículas y las ventanas flotantes permanecen en el equipo. Toque el nombre de la pestaña actual en la parte superior para elegir otra pestaña del mismo tile.
- **Barras laterales:** Deslice el dedo hacia la derecha para abrir los espacios de trabajo, donde encontrará las pestañas de los demás tiles. Deslícelo hacia la izquierda para abrir los archivos. Los botones de la parte superior hacen lo mismo.
- **Menús:** Mantenga presionada una pestaña o una fila para abrir su menú.
- **Teclas de la terminal:** Cuando el teclado en pantalla está abierto en una terminal, una barra situada encima de él ofrece `Esc`, `Tab`, `^C`, las teclas de flecha y los símbolos habituales del shell (`|`, `/`, `-`, `~`), además de `Ctrl` y `Alt`, que se aplican solo a la tecla siguiente. Al tocar la terminal, el teclado permanece abierto. Para cerrarlo, toque **Hide Keyboard** en el extremo derecho de la barra.
- **Notificaciones:** LeapMux no envía notificaciones push. Abra la página para ver qué agentes esperan su respuesta.

## Usar HTTPS {#use-https}

Una VPN privada ya cifra la conexión, por lo que no necesita HTTPS dentro de ella.

Para una dirección con HTTPS, coloque un servidor web delante de LeapMux. Consulte [Proxy inverso](/docs/self-hosting/reverse-proxy/). Si quiere acceder a LeapMux desde cualquier lugar o compartirlo con otros usuarios, [aloje un Hub](/docs/guides/host-a-hub/) en un servidor.

## Desactivar el acceso {#stop-the-access}

Vuelva a abrir **Preferences → Administration → Network Access**. Haga clic en **×** junto a la dirección y, después, en **Apply**.

## Si algo sale mal {#if-something-goes-wrong}

- **El teléfono no puede abrir la página:** Compruebe que el equipo no está suspendido, que ambos dispositivos están en la misma red y que la dirección empieza por `http://`. Un firewall en el equipo debe permitir las conexiones entrantes al puerto `4327`.
- **La dirección muestra “bind failed”:** El equipo ya no tiene esta dirección. Su router puede asignarle una dirección nueva en cualquier momento. Elimine la fila y añada la dirección actual. Una dirección fija en los ajustes de su router evita este problema.
- **La página dice “Set a Password to Continue”:** La cuenta `solo` aún no tiene contraseña. Establézcala de inmediato, porque la primera persona que abra la página puede establecerla.
- **No se puede copiar:** Algunos navegadores no permiten el acceso al portapapeles en una página sin HTTPS.

## Páginas relacionadas {#related}

- [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/): mantenga los agentes en marcha mientras usted no está.
- [Permisos y aprobaciones](/docs/agents/permissions/): responda a las preguntas de un agente.
- [Modelo de confianza](/docs/security/trust-model/): quién puede controlar LeapMux sin escribir una contraseña.
