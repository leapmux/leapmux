---
title: "Pestañas de navegador"
description: "Abra una página web en vivo junto a sus agentes, úsela o vea cómo la usa un agente, pregunte sobre un elemento e inicie sesión cuando un agente lo necesite."
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

Una **pestaña de navegador** muestra una página web en vivo junto a sus agentes. Usted y sus agentes comparten la página: una parte la controla y la otra observa. El navegador se ejecuta en la máquina de su agente, por lo que `localhost` es esa máquina. El servidor de desarrollo de un agente se abre sin un túnel, también en una máquina remota.

Esta página es para usted, frente a la pantalla. Los agentes usan comandos, que explica la página [Dejar que un agente use el navegador](/docs/cli/agent-browser/). Para elegir o restringir el navegador de una máquina, consulte [Navegador en un Worker](/docs/self-hosting/worker-browser/).

## Abrir una página {#open-a-page}

1. Seleccione la pestaña del agente cuya página quiere ver. La nueva pestaña de navegador usa la misma máquina y la misma carpeta.
2. Haga clic en **New Browser** (un globo terráqueo) en la [barra de pestañas](/docs/workspace/open-a-tab/), o presione `⇧⌘B` / `Ctrl+Shift+B`.
3. Escriba una dirección en **URL**, como `localhost:5173`.
4. Haga clic en **Open**.

La página aparece en la pestaña. Una línea situada encima de ella indica **You control this browser. Agents wait.** (usted controla este navegador y los agentes esperan).

La primera pestaña de navegador en una máquina tarda más, porque LeapMux descarga un navegador de unos 200 MB. Nunca usa el Chrome que usted utiliza, así que una pestaña de navegador no tiene sus extensiones ni sus inicios de sesión.

Si no conoce el puerto, deje **URL** vacío. La página en blanco enumera los servidores de desarrollo que se ejecutan en la máquina, y el agente o la terminal que ejecuta cada uno. Haga clic en un servidor para abrirlo.

La dirección puede ser un puerto, un host o una URL completa. Sin `http://` ni `https://`, LeapMux usa `http://` para un puerto, `localhost`, una dirección IP privada y un nombre sin punto, como `devbox`. Usa `https://` para cualquier otro host. Una pestaña de navegador abre solo direcciones `http://` y `https://` y la página en blanco `about:blank`, por lo que no puede abrir un archivo con `file://`.

## Usar la página {#use-the-page}

Mientras usted controla la pestaña, la página recibe sus clics y sus teclas, y las acciones de copiar y pegar usan el portapapeles de su dispositivo.

- **Varias páginas:** Una pestaña de navegador contiene hasta 16 páginas. Un enlace que abre una ventana nueva añade una página. Cambie de página en el menú **Pages**, que muestra la página actual, como `p1`.
- **Retroceder y avanzar:** Mientras una pestaña de navegador tiene el foco, **Go Back** y **Go Forward** recorren primero el historial propio de la página y después continúan por su [historial de navegación de LeapMux](/docs/workspace/tabs/#navigate-back-and-forward).
- **Probar un diseño para teléfonos:** Abra **Viewport Size** y seleccione **390 × 844**. Con **Fit to Pane**, la página vuelve a adaptarse al tamaño del tile.
- **Dos cuentas a la vez:** Cada pestaña de navegador efímera tiene sus propias cookies. Inicie sesión con una cuenta distinta en cada pestaña, o use un perfil persistente como se explica más abajo.
- **Archivos:** Cuando la página solicite un archivo, elija uno con **From this device** o con **From Artifacts**. Puede adjuntar como máximo 8 archivos a la vez, con 15 MiB en total.
- **En un teléfono:** Toque un campo de texto para escribir. Si el teclado no se abre, toque **Show Keyboard**. La página no permite hacer zoom con los dedos. **Select Element**, **Activity** y **Record** están en el menú **More** (`⋯`).

## Tomar el control y devolverlo {#take-control-and-hand-it-back}

La línea situada encima de la página indica quién controla la pestaña.

| La línea indica | Qué puede hacer |
| --- | --- |
| **Agents control this browser** | Observar. La página ignora sus clics y sus teclas. |
| **You control this browser. Agents wait.** | Usar la página. Un agente no puede hacer clic, escribir ni abrir una dirección. |

{{< screenshot src="browser-tab-agent-control" alt="Pestaña de navegador con la página de ajustes de una aplicación de facturación. La barra de herramientas está desactivada, y la línea situada encima de la página muestra “Agents control this browser” junto al botón para tomar el control." caption="Un agente controla esta pestaña. Usted observa hasta que tome el control." >}}

Una pestaña que abre un agente comienza bajo el control de los agentes. Una pestaña que abre usted comienza bajo su control.

- **Take Control** surte efecto de inmediato. Cancela la acción que el agente ejecuta en ese momento, y el agente recibe un error.
- **Hand Back** deja que los agentes continúen.
- **To:** selecciona un agente. Sus comandos usan esta pestaña de forma predeterminada, y el agente recibe los elementos que usted señala.

Mientras usted controla la página, un agente todavía puede leerla, hacer capturas de pantalla y grabar la pestaña.

## Preguntar sobre un elemento {#ask-about-an-element}

Señale una parte de la página en lugar de describirla. La página [Señalar un elemento de la página para corregirlo](/docs/guides/fix-a-page-element/) muestra un ejemplo completo.

1. Haga clic en **Select Element** (un punto de mira) en la barra de herramientas, o presione `⇧⌘E` / `Ctrl+Shift+E`. Si un agente controla la pestaña, LeapMux toma el control por usted y lo devuelve después de su clic.
2. Haga clic en el elemento de la página. En una pantalla táctil, toque el elemento y, a continuación, toque **Use This Element**. Presione `Esc` para cancelar.
3. Escriba su pregunta o su petición en el cuadro **Element** y seleccione el agente en **To:**.
4. Haga clic en **Send**. Se abre la pestaña del agente. Mientras el agente trabaja, otros dos botones reemplazan a **Send**: **Queue** envía el elemento después del turno en curso, y **Steer** lo añade al turno en curso.
5. Si usted controla la pestaña, haga clic en **Hand Back** cuando el agente necesite la página.

{{< screenshot src="browser-pick-popover" alt="Cuadro Element sobre un botón Save seleccionado. Muestra el rol y el nombre del botón, su archivo fuente y su línea, una imagen del botón, una nota, el menú To y el botón Send." caption="El cuadro muestra el elemento, su línea de código fuente y una imagen. El agente los recibe con su nota." >}}

El agente también recibe la dirección de la página, los estilos y el HTML del elemento, y los errores recientes. Recibe la imagen solo cuando admite imágenes.

Para preguntar sobre el elemento sin enviar un mensaje al agente, haga clic en **Ask in Side Chat…** en la parte superior del cuadro. El cuadro se cierra, y su nota se convierte en la pregunta. Un [chat paralelo](/docs/agents/side-chats/) no recibe la imagen.

La línea de código fuente requiere una compilación de desarrollo de la página, y algunos frameworks necesitan un plugin. Consulte [Cuándo aparece la línea de código fuente](/docs/guides/fix-a-page-element/#when-the-source-line-appears).

## Iniciar sesión para un agente {#sign-in-for-an-agent}

Un agente puede pedirle que realice un paso que él no puede hacer, como un inicio de sesión o un captcha.

{{< callout type="warning" >}}
**Un agente puede leer la contraseña que usted envía.** LeapMux oculta las contraseñas solo en algunos lugares, como el texto de un campo de contraseña. No oculta los datos que envía una solicitud, y su solicitud de inicio de sesión suele contener su contraseña. Un agente puede leerla, incluso mientras usted controla la pestaña. Después de que usted devuelve la pestaña, el agente usa el sitio como si fuera usted y puede leer su sesión. Inicie sesión solo con una cuenta que pueda confiar al agente, como una cuenta de prueba.
{{< /callout >}}

1. LeapMux le notifica que el agente le pide que tome el control de una pestaña de navegador. Abra la pestaña. La línea situada encima de la página muestra la petición del agente.
2. Inicie sesión en la página.
3. Haga clic en **Hand Back**.

## Observar, grabar y guardar {#watch-record-and-save}

- **Activity** enumera lo que los agentes hicieron en esta pestaña. No enumera las acciones que realizó usted.
- **Record** graba la pestaña hasta que vuelva a hacer clic en el botón. Cuando usted cambia el tamaño de la página durante una grabación, la grabación mantiene el tamaño de su primera imagen, con franjas negras. Abra **Activity** para reproducir una grabación. Las grabaciones de una máquina comparten 500 MB. Cuando el espacio se llena, LeapMux elimina las grabaciones antiguas, primero las de los agentes.
- **Downloads** aparece después de que una página descarga un archivo. Seleccione un archivo para guardarlo en su dispositivo.
- **More** (`⋯`) guarda la página como [artefacto](/docs/workspace/artifacts/): una captura de pantalla, un informe con capturas de pantalla en tres tamaños o un informe de diagnóstico. El informe de diagnóstico contiene una captura de pantalla, los errores de la consola, las solicitudes y la actividad.

Cuando cierra la pestaña de navegador, LeapMux elimina las grabaciones y las descargas de esa pestaña. Los artefactos se conservan.

### Observar en una ventana independiente {#watch-in-a-separate-window}

Cuando el navegador se ejecuta en su propio Mac, haga clic en **Open in Window** en la barra de herramientas para ver la página en una ventana propia. Mientras un agente controla la pestaña, la ventana ignora sus clics y sus teclas. Para ocultar la ventana, haga clic en **Hide Window**. No cierre la ventana en sí, porque entonces la página vuelve a cargarse. Linux y Windows no tienen esta ventana.

## Abrir la página en su propio navegador {#open-the-page-in-your-own-browser}

En LeapMux Desktop, seleccione **More** (`⋯`) → **Open in System Browser**. La aplicación web no tiene esta opción.

Para la página `localhost` de una máquina remota, LeapMux Desktop abre primero un [túnel](/docs/machines/tunnels/). El túnel permanece abierto hasta que lo elimine. Cuando el puerto de la página está en uso en su equipo, el túnel usa otro puerto, y LeapMux le indica cuál. En ese caso, un inicio de sesión que espera el primer puerto puede fallar.

## Usar la red de otra máquina {#use-the-network-of-another-machine}

Normalmente, una página usa la red de la máquina que ejecuta el navegador. Puede separar ambas en el lanzador:

- **Run the browser on** es la máquina que ejecuta el navegador.
- **Reach the network of** es la máquina cuya red usa la página. `localhost` es esa máquina.

Por ejemplo, ejecute el navegador en su equipo portátil y acceda a la red de un servidor de compilación que no puede ejecutar un navegador. Para cambiar la red más adelante, abra una pestaña nueva.

## Conservar los inicios de sesión con un perfil {#keep-sign-ins-with-a-profile}

De forma predeterminada, una pestaña de navegador se inicia con un perfil vacío y olvida sus inicios de sesión cuando el navegador se detiene. Para conservar las cookies y el almacenamiento local tras las detenciones por inactividad y los reinicios de la máquina, elija un **perfil persistente**:

1. Haga clic en **New Browser** (`⇧⌘B` / `Ctrl+Shift+B`) para abrir el lanzador del navegador.
2. Debajo de **Browser profile**, seleccione un perfil existente o haga clic en **Manage Profiles…** para crear, renombrar o eliminar perfiles en ese Worker.
3. Haga clic en **Open**.

{{< screenshot src="browser-profiles" alt="El cuadro de diálogo Manage Browser Profiles con perfiles persistentes, su estado inactivo y los botones Rename y Delete" caption="Cree, renombre o elimine perfiles de navegador persistentes en ese Worker." >}}

- **Una pestaña a la vez:** Cada perfil pertenece a una sola pestaña de navegador a la vez en su Worker. Abra un perfil solo cuando ninguna otra pestaña lo esté usando.
- **Guardado en el Worker:** LeapMux conserva el directorio del perfil en el Worker al que pertenece. Detener el navegador o reiniciar el Worker mantiene el perfil.
- **Eliminar para borrar:** Haga clic en **Delete** en **Manage Profiles…** (o ejecute `leapmux browser profile delete`) para eliminar el perfil y sus datos guardados del navegador. No puede eliminar un perfil mientras una pestaña lo está usando.
- **Barra de herramientas del navegador:** Una pestaña que usa un perfil persistente muestra el nombre del perfil en la barra de herramientas del navegador, junto a la barra de direcciones.

## Cuándo se detiene el navegador {#when-the-browser-stops}

Una página sigue en ejecución mientras usted usa otra pestaña, otro espacio de trabajo u otro dispositivo. Se detiene en estos casos:

- **Ninguna pestaña de navegador de esa máquina estuvo en uso durante 15 minutos.** Una pestaña está en uso mientras se muestra en una pantalla, mientras graba, mientras su ventana independiente está abierta y mientras un agente ejecuta un comando en ella.
- **Usted archivó el espacio de trabajo.**
- **LeapMux se reinició en esa máquina.**

Cuando vuelve a abrir la pestaña, o hace clic en **Start Again** en ella, LeapMux carga la última dirección de la página actual. En una pestaña efímera, las demás páginas, los inicios de sesión y el texto sin guardar se pierden. En una pestaña con un perfil persistente, sus cookies y su almacenamiento local se recuperan cuando el navegador se inicia de nuevo.

## Si algo sale mal {#if-something-goes-wrong}

- **“This Worker cannot run a browser”:** La pestaña muestra el motivo. Cuando un solo comando resuelve el problema, la pestaña también muestra ese comando. Haga clic en **Run in Terminal** para ejecutarlo en ese Worker, o haga clic en **Copy** para ejecutarlo usted mismo. La terminal se abre en una ventana flotante junto a la pestaña y la pestaña repite la comprobación automáticamente cuando termina el comando. En un teléfono, la terminal se abre en el mismo tile y la pestaña vuelve a comprobar el estado al regresar a ella. Consulte [Navegador en un Worker](/docs/self-hosting/worker-browser/).
- **La imagen de la página ya no cambia:** Seleccione **More** (`⋯`) → **Reload Session** para volver a conectar la pestaña con el navegador.
- **La página se cerró de forma inesperada:** LeapMux vuelve a abrir la página. Si se cierra otra vez antes de cargarse, abra una página nueva con **Pages** → **New Page**.
- **“at most 16 browser tabs run at once on this Worker”:** Cierre las pestañas de navegador que no necesite. Una pestaña cuyo navegador se detuvo también cuenta hasta que la cierre.
- **El campo de dirección y los botones están desactivados:** Un agente controla la pestaña. Haga clic en **Take Control**. En un espacio de trabajo archivado, desarchive primero el espacio de trabajo.

## Páginas relacionadas {#related}

- [Dejar que un agente use el navegador](/docs/cli/agent-browser/): los comandos y lo que un agente puede leer.
- [Señalar un elemento de la página para corregirlo](/docs/guides/fix-a-page-element/): un ejemplo de principio a fin.
- [Artefactos](/docs/workspace/artifacts/): conserve, compare y cite una captura de pantalla.
