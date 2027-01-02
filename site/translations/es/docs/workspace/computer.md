---
title: "Pestañas de Computer"
description: "Transmita el escritorio de la máquina de un Worker junto a sus agentes, comparta el control con un agente, escriba secretos en privado y señale elementos."
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

Una pestaña de Computer (**Computer tab**) muestra el escritorio de la máquina de un Worker junto a sus agentes. Usted y un agente lo comparten: una parte controla el escritorio mientras la otra observa.

{{< screenshot src="computer-agent-control" alt="Pestaña de Computer con un escritorio en el que una aplicación muestra facturas. La línea situada encima del escritorio indica qué agente controla este equipo, junto al botón Take Control. El cursor del agente está sobre el botón Export CSV de la aplicación." caption="Un agente trabaja en el escritorio. Usted observa hasta que tome el control." >}}

Computer Use está desactivado de forma predeterminada en todos los Workers. Para activarlo, primero [configure la máquina del Worker](/docs/workspace/computer-setup/).

## Abrir una pestaña de Computer {#open-a-computer-tab}

1. Haga clic en **New Computer** en la [barra de pestañas](/docs/workspace/open-a-tab/), o presione `⇧⌘U` / `Ctrl+Shift+U`.
2. Seleccione el Worker (**Host Worker**) y el modo de sesión (**Session mode**), y haga clic en **Open Computer**.

| Modo de sesión | Qué muestra | Dónde funciona |
| --- | --- | --- |
| **Physical** | El escritorio del usuario que inició sesión. Un Worker puede tener solo una pestaña de este tipo a la vez. | macOS, Windows y Linux con X11, pero no con Wayland |
| **Virtual** | Un escritorio aislado sin pantalla | Solo Linux, donde es el modo predeterminado |

Antes de abrir el escritorio físico, cierre todo lo que un agente u otro observador de la pestaña no deba ver. La sección [Proteger sus secretos](#protect-your-secrets) indica qué pueden ver.

Un escritorio virtual está vacío al principio, y sus aplicaciones tienen sus propios ajustes, sin las sesiones que usted inició. Un agente inicia los programas en él.

## Compartir el control y devolverlo {#share-control-and-hand-it-back}

La línea situada encima del escritorio indica quién tiene el control.

| La línea indica | Qué puede hacer |
| --- | --- |
| **An agent controls this computer.** | Observar |
| **You control this computer. Agents wait.** | Usar el escritorio. Un agente no puede actuar, pero aún puede leer la pantalla. |
| **Local user controls this computer. Remote actions are paused.** | Observar, tomar el control o dárselo a un agente. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | Observar o tomar el control. |

En una pestaña nueva, el usuario local controla un escritorio físico. Es la persona que está ante la máquina del Worker. Ante un escritorio virtual no hay nadie, así que un agente trabaja en él sin que usted haga clic.

- **Take Control** funciona de inmediato, incluso mientras un agente actúa.
- **Resume Agent** da el control al agente de **To:**. En un escritorio virtual, el agente necesita este clic solo después de haberle pedido ayuda a usted.
- **Hand Back** da el control al agente de **To:**. Cuando usted no seleccionó ninguno, el usuario local tiene el control de un escritorio físico, y nadie tiene el control de un escritorio virtual.

{{< screenshot src="computer-user-control" alt="Línea situada encima del escritorio con el texto “You control this computer. Agents wait.” junto a los botones Private Entry y Hand Back." caption="Cuando usted toma el control, la línea ofrece Private Entry y Hand Back." >}}

Un agente que no envía ninguna solicitud durante 5 minutos pierde el control. En un escritorio físico, haga clic en **Resume Agent** para devolvérselo. En un escritorio virtual, el agente vuelve a tomar el control con su siguiente acción. Cuando usted cierra su vista mientras tiene el control, lo pierde después de 5 minutos. En un escritorio virtual, el agente puede volver a actuar a partir de ese momento.

Cuando selecciona otro agente en **To:**, el agente anterior pierde el control de inmediato, y la imagen continúa. En un escritorio físico, haga clic en **Resume Agent** para que el agente nuevo empiece. En un escritorio virtual, el agente nuevo puede empezar sin que usted haga clic.

Mientras usted tiene el control, está en Private Entry o graba, ningún agente puede cerrar la pestaña ni seleccionar otro agente para ella. Esto también se aplica a un comando `leapmux` en una pestaña de terminal de LeapMux.

Todas las vistas de una pestaña muestran la misma pantalla. Mientras usted tiene el control, solo la vista en la que tomó el control puede seleccionar la pantalla.

### Usar el escritorio {#use-the-desktop}

Haga clic primero en **Take Control**.

- **Pantalla táctil:** Toque para hacer clic y deslice para desplazarse. Cuando el botón **1:1** muestra el escritorio en su tamaño real, mueva la imagen con dos dedos. Con un dedo no se puede arrastrar ni hacer clic con el botón derecho.
- **Atajos de LeapMux:** Se quedan en LeapMux. Para enviarlos al escritorio, seleccione **Send LeapMux Shortcuts to Desktop** en el menú **More Computer Options**. Los atajos de su sistema y de su navegador web, como `Ctrl+W`, siempre se quedan en la máquina que usted usa.
- **Option en un Mac:** `⌥` con una letra escribe el carácter de su propio teclado, como `€`. Por eso, desde un Mac no puede enviar un atajo formado solo por `Alt` y una letra.
- **Programas con derechos de administrador en Windows:** Windows rechaza las entradas de LeapMux en un programa de este tipo. El usuario local debe usar ese programa en la máquina.

## Detener el control en la máquina {#stop-control-at-the-machine}

Una persona que está ante la máquina del Worker puede terminar el control del escritorio físico con el atajo de detención: `⌃⌥Esc` en macOS y `Ctrl+Alt+Esc` en Windows y Linux. Ni un agente ni un observador pueden presionarlo de forma remota. El mouse y las demás teclas de la máquina no detienen el control.

Un borde verde azulado señala la pantalla que controla usted o un agente. La etiqueta de la parte superior indica quién tiene el control y con qué atajo se detiene. Durante Private Entry, el borde y el punto cambian a color ámbar.

En Linux, el indicador aparece en las capturas y grabaciones del escritorio físico. Al hacer clic en el indicador, la aplicación que está debajo recibe el clic.

{{< callout type="warning" >}}
**El atajo de detención no funciona en todas las situaciones.** En macOS, no tiene efecto mientras un campo de contraseña tiene el foco. Haga clic primero fuera del campo. En Windows, es posible que no tenga efecto mientras un programa con derechos de administrador tiene el foco. Para detener el control en cualquier situación, ejecute `leapmux daemon worker computer disable` en la máquina.
{{< /callout >}}

## Cuándo pausa LeapMux la sesión {#when-leapmux-pauses-the-session}

LeapMux pausa la sesión en estos casos:

- El usuario local presiona el atajo de detención.
- El usuario que inició sesión cierra la sesión, o la máquina cambia a la sesión de otro usuario.
- La pantalla que muestra la pestaña se desconecta, o cambia su tamaño o su posición. En Windows y Linux, un cambio en cualquier pantalla pausa la sesión.
- En un Mac, alguien detiene la captura de la pantalla desde la barra de menús.
- En Linux, LeapMux ya no puede leer ningún teclado, por lo que no puede detectar el atajo de detención.
- LeapMux Computer Use se detiene o pierde la conexión con el Worker.

Una pausa le quita el control a usted o al agente, y suelta todas las teclas y los botones del mouse que están presionados. También detiene el sonido y la grabación, y ninguna vista muestra ya el escritorio.

La pestaña muestra el motivo. Después de una pausa, LeapMux nunca continúa automáticamente:

1. Realice el paso en la máquina, como volver a iniciar sesión.
2. Haga clic en **Hand Back / Resume**. Después de una pausa, un escritorio virtual también necesita este clic. A continuación, el control pasa a la misma parte que después de **Hand Back**. En el modo `observe`, el botón es **Resume Viewing**.

### Cuando el sistema no proporciona ninguna imagen durante un tiempo {#when-the-system-gives-no-picture-for-a-time}

Una pantalla de bloqueo y una solicitud del sistema no pausan la sesión. La parte que tiene el control puede usarlas como cualquier otra ventana. Sin embargo, el propio sistema puede retirar la imagen o rechazar las entradas:

- **Windows:** Windows muestra su pantalla independiente para un permiso o para el bloqueo.
- **macOS:** La pantalla entra en reposo, macOS no proporciona ninguna imagen de su pantalla de bloqueo o LeapMux Computer Use perdió el permiso para controlar todas las aplicaciones.
- **Linux:** La pantalla de bloqueo de la máquina se ejecuta en otra consola.

En ese caso, la pestaña muestra el motivo sobre la última imagen, y la sesión continúa automáticamente cuando el sistema lo permite. La misma parte mantiene el control. Hasta que la sesión continúe, una grabación muestra la última imagen.

Mientras alguien observa de forma remota el escritorio físico de usted, o lo graba, la pantalla del equipo permanece encendida y el equipo no se bloquea automáticamente. Esto se aplica a macOS, GNOME y KDE. Bloquee usted el equipo cuando se aleje de él, o cierre la vista.

## Proteger sus secretos {#protect-your-secrets}

**LeapMux no oculta ninguna aplicación.** Un agente, un observador y una grabación ven todo lo que hay en el escritorio, incluido un gestor de contraseñas abierto. Un agente que tiene el control también puede hacer clic y escribir en el gestor de contraseñas.

- **Cierre o bloquee su gestor de contraseñas** antes de compartir el escritorio.
- **Los agentes no pueden leer el valor de un campo de contraseña.** Cuando la aplicación muestra la contraseña en la pantalla, pueden verla.
- **LeapMux no lee una contraseña copiada** cuando la aplicación la marcó como privada en el portapapeles. Sin esta marca, un agente puede leerla.

### Private Entry {#private-entry}

Use Private Entry para escribir usted un secreto. Durante ese tiempo, solo la vista de usted muestra el escritorio, y ningún agente puede leer la pantalla ni actuar.

{{< callout type="warning" >}}
**Private Entry no cubre la pantalla de la máquina del Worker.** Una persona situada ante ella sigue viendo el escritorio. Después de que usted salga, los demás observadores y los agentes también vuelven a ver el escritorio. Antes de salir, cierre todo lo que ellos no deban ver.
{{< /callout >}}

1. Haga clic en **Take Control** y, a continuación, en **Private Entry**. El sonido y la grabación se detienen.
2. Escriba el secreto.
3. Haga clic en **Exit Private Entry**. Usted mantiene el control hasta que haga clic en **Hand Back**. Para volver a grabar, inicie una grabación nueva.

Private Entry también termina cuando su vista pierde la conexión. En ese caso, usted pierde el control.

## Preguntar sobre un elemento {#ask-about-an-element}

1. Haga clic en **Point & Ask** (una cruz de mira) en la barra de herramientas, o presione `⇧⌘E` / `Ctrl+Shift+E`.
2. Haga clic en un elemento o arrastre sobre una región. Presione `Esc` para cancelar.
3. Escriba una nota. Para enviar la selección a un agente, selecciónelo en **To:** y haga clic en **Send**. Para hacer una pregunta en privado junto a la selección, haga clic en **Ask in Side Chat…**.

Un [chat paralelo](/docs/agents/side-chats/) recibe su nota y el texto de la selección. No recibe ninguna imagen ni puede controlar el escritorio, hacer una captura de pantalla o realizar una grabación. Cuando arrastra el puntero sobre una región, LeapMux Computer Use lee en el Worker el texto de la imagen seleccionada. No guarda la imagen para el chat paralelo. Si no encuentra texto o no puede leer la imagen, seleccione otra región.

{{< screenshot src="computer-pick-popover" alt="Cuadro debajo del botón Export CSV seleccionado. Muestra el rol y el nombre del botón, su aplicación, una imagen del botón, una nota, el menú To y el botón Send." caption="El cuadro muestra el elemento y su imagen. El agente los recibe junto con la nota que usted escribió." >}}

Para conservar la imagen del elemento como [artefacto](/docs/workspace/artifacts/), haga clic en **Save Crop as Artifact**.

## Grabar y revisar {#record-and-review}

- **Save Screenshot as Artifact** conserva una sola imagen del escritorio.
- **Start Recording** graba el escritorio sin sonido hasta que usted haga clic en **Stop Recording**, hasta que la sesión se pause o hasta que comience Private Entry. Cuando usted selecciona otra pantalla, la grabación mantiene el tamaño de su primera imagen, con franjas negras.
- **Activity & Recordings** reproduce las grabaciones y guarda una imagen o un clip como artefacto. Durante la reproducción, un anillo marca cada clic de un agente, y un recuadro marca el área que cambió.

{{< screenshot src="computer-recording-player" alt="Reproductor con una grabación. Un anillo marca un clic en el botón Export CSV, y un recuadro marca el área que cambió. La lista Action timeline, junto a la imagen, muestra el momento del clic." caption="Haga clic en una acción de la lista para ir al momento en que ocurrió." >}}

Durante 90 días, **Activity & Recordings** también enumera quién tuvo el control, cada acción de un agente, cada pausa y cada cambio de la política. Esta lista nunca contiene el texto que alguien escribió.

Las grabaciones de las pestañas de Computer y de navegador comparten 500 MB en cada máquina. Cuando el espacio se llena, LeapMux elimina las grabaciones antiguas, primero las de los agentes. Cuando cierra la pestaña de Computer, LeapMux elimina las grabaciones de esa pestaña. Los artefactos se conservan.

## Dejar que un agente use el escritorio {#let-an-agent-use-the-desktop}

1. Pida al agente que abra una pestaña de Computer, o seleccione el agente en **To:** en una pestaña que usted abrió.
2. En un escritorio físico, haga clic en **Resume Agent**.
3. El agente puede pedirle ayuda, por ejemplo con un inicio de sesión. En ese caso, la pestaña muestra la petición del agente, y usted recibe una notificación en LeapMux y en los canales de mensajería que conectó. Haga clic en **Take Control**, realice el paso y haga clic en **Hand Back**.

{{< callout type="warning" >}}
**Mientras usted tiene el control, un agente aún puede ver la pantalla.** Ve el nombre de usuario de usted, un código de un solo uso y las páginas posteriores al inicio de sesión, pero no el valor de un campo de contraseña. Inicie [Private Entry](#private-entry) antes de un paso de este tipo.
{{< /callout >}}

Un agente usa los comandos de [`leapmux computer`](/docs/reference/commands/computer/). En un escritorio de Linux, puede iniciar cualquier programa de la máquina del Worker con los derechos de usted, y el permiso `computer:write` lo autoriza.

Los agentes leen los nombres de los botones y los campos, lo que es más rápido y más exacto que una imagen. En Linux, algunas aplicaciones, como Firefox, los muestran solo cuando un agente las inicia con `leapmux computer app open`. Ejecute `leapmux guide computer` para ver la lista.

Si ya conoce los pasos siguientes, ejecute los comandos por lotes. Por ejemplo, si un formulario tiene un campo con la etiqueta Parcel y un botón Submit, ejecute este comando en un shell de Unix.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

Cada línea busca la etiqueta que indica. Una coincidencia exacta tiene prioridad sobre una coincidencia parcial. Si coinciden varios controles, la ejecución del lote se detiene y se muestran las referencias de esos controles. Use una referencia para seleccionar uno. El diff enumera los controles que aparecieron, desaparecieron o cambiaron.

- Use `leapmux computer wait --app "System Settings" --focused` para comprobar si Ajustes del Sistema (System Settings) recibirá lo que escriba. Sin `--focused`, la espera también termina si la ventana está visible en segundo plano.
- Use `leapmux computer find Parcel --wait 5s --context` para buscar una etiqueta o un valor y ver el elemento padre y la posición. Lea el valor del resultado con `leapmux computer read e5 --value`. Sustituya `e5` por la referencia que devolvió la búsqueda.
- Use `leapmux computer snapshot -i` para ver los controles interactivos habituales. Añada `--within e5` para ver una sola rama del árbol. Use una instantánea completa para los controles personalizados.
- Añada `--offscreen` a `find` para incluir los controles que están fuera del área visible. Al actuar sobre una referencia marcada como `offscreen`, LeapMux pide a la aplicación que se desplace hasta el control. Algunas aplicaciones crean los controles solo cuando se hacen visibles.
- Arrastre de una referencia a otra o de una posición a otra, o indique una etiqueta para cada extremo, como en `leapmux computer drag --from-name Amber --to-name Sent`.
- Use `leapmux computer ocr --region 100,150,720,400 --plain` para leer el texto de un rectángulo. Los números indican el borde izquierdo, el borde superior, el ancho y la altura en coordenadas del escritorio. Omita `--plain` para conservar las referencias y las coordenadas del escritorio.

`fill` indica `confirmed` solo cuando LeapMux lee el texto solicitado en el campo de destino. Un cambio en la imagen por sí solo no basta para confirmarlo. LeapMux nunca lee el contenido de un campo de contraseña.

La tabla se aplica a los valores en formato ISO, como `2027-01-15`, `2027-01`, `14:30` o `2027-01-15T14:30`. Antes de escribir, `fill` comprueba que el navegador y el orden de las partes accesibles del campo coincidan con la tabla. Después de escribir, lee el resultado completo. Las letras indican el año (Y), el mes (M), el día (D), la hora (h), el minuto (m) y el indicador AM/PM (P).

| Sistema y navegador | Fecha | Mes | Hora | Fecha y hora locales | Formato del campo de texto |
|---|---|---|---|---|---|
| Safari en macOS | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Chrome en macOS | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Edge en Windows | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Chrome en Linux | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Firefox (snap) en Linux | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

Cuando una aplicación no tiene esos nombres, un agente puede reconocer el texto de la imagen. LeapMux Computer Use hace esto en la máquina del Worker, por lo que la imagen nunca sale de la máquina para ello.

## Páginas relacionadas {#related}

- [Configurar Computer Use](/docs/workspace/computer-setup/): prepare una máquina, y active o desactive Computer Use.
- [Pestañas de navegador](/docs/workspace/browser/): comparta una página web en lugar de un escritorio.
