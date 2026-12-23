---
title: "Señalar un elemento de la página para corregirlo"
description: "Abra su servidor de desarrollo junto a un agente, haga clic en el elemento que está mal y envíeselo con una nota, su línea de código fuente y una imagen."
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

Un botón de su página no funciona, y usted no sabe qué archivo lo genera. Esta guía muestra cómo hacer clic en el botón y enviarlo a un agente. El agente recibe el elemento, una imagen de este y, en la mayoría de los casos, el archivo de código fuente y la línea.

## Antes de empezar {#before-you-begin}

- Un proyecto web que inicie un servidor de desarrollo, por ejemplo, con `npm run dev`.
- Un agente en la carpeta de ese proyecto. Consulte [Iniciar un agente](/docs/agents/start-an-agent/).

## Enviar el elemento al agente {#send-the-element-to-the-agent}

1. Haga clic en **New Terminal** en la barra de pestañas, abra la terminal en la carpeta del proyecto e inicie el servidor de desarrollo. Anote su puerto, por ejemplo, `5173`.
2. Haga clic en **New Browser** en la barra de pestañas, o presione `⇧⌘B` / `Ctrl+Shift+B`. Escriba el puerto en **URL** y haga clic en **Open**. Aparece su página. El navegador se ejecuta en la máquina de su agente, por lo que esto también funciona con una máquina remota.
3. Haga clic en el icono **Select Element** de la barra de herramientas, o presione `⇧⌘E` / `Ctrl+Shift+E`.
4. Haga clic en el elemento que está mal. Se abre el cuadro **Element**, que muestra su nombre, su línea de código fuente y una imagen.
5. Escriba qué está mal, por ejemplo:

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. Seleccione su agente en el menú **To:** y haga clic en **Send**. Se abre la pestaña del agente, y este empieza a trabajar. Si el agente ya está trabajando, seleccione **Queue** para enviar el elemento después del turno, o **Steer** para añadirlo al turno.

{{< screenshot src="browser-pick-popover" alt="El cuadro Element sobre un botón Save. Muestra el nombre del botón, la línea de código fuente src/SaveBar.tsx:8, una imagen del botón, una nota, el menú To y el botón Send." caption="El agente recibe el elemento, su línea de código fuente, la imagen y la nota que usted escribió." >}}

## Comprobar la corrección {#check-the-correction}

1. Vuelva a la pestaña de navegador. La mayoría de los servidores de desarrollo cargan de nuevo la página cuando cambia un archivo. Si el suyo no lo hace, haga clic en **Reload**.
2. Pruebe de nuevo el elemento. Si sigue mal, selecciónelo otra vez e indique al agente lo que ve ahora.
3. Para que el agente pruebe la página por sí mismo, haga clic en **Hand Back**. La línea situada encima de la página indica **Agents control this browser** (los agentes controlan este navegador). Pida al agente que haga clic en el elemento y que le informe del resultado.

## Dejar que el agente lo haga todo {#let-the-agent-do-all-of-it}

Un agente con las [Agent Skills](/docs/cli/agent-skills/) puede abrir la página, encontrar el problema y comprobar su propia corrección. Envíele este mensaje:

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## Desde la línea de comandos {#from-the-command-line}

Ejecute estos comandos en una pestaña de terminal de LeapMux. Sustituya `5173` por su puerto. El primer comando abre la página en una pestaña de navegador nueva:

```sh
leapmux browser open http://localhost:5173 --focus
```

Seleccione un elemento en esta pestaña, como en los pasos 3 y 4. Si la línea situada encima de la página indica que la controlan los agentes, LeapMux toma el control para la selección. Después, vuelva a la pestaña de terminal. Este comando muestra lo que usted seleccionó y guarda la imagen en un archivo:

```sh
leapmux browser picks --all --save-crops
```

La página [Dejar que un agente use el navegador](/docs/cli/agent-browser/) enumera los comandos para hacer clic, escribir texto y comprobar una página.

## Cuándo aparece la línea de código fuente {#when-the-source-line-appears}

LeapMux obtiene el archivo y la línea de código fuente a partir de la compilación de desarrollo de la página:

- **React y Svelte:** No es necesaria ninguna configuración.
- **Vue:** LeapMux muestra el archivo. Para obtener también la línea, añada `vite-plugin-vue-inspector`.
- **Solid:** Añada `solid-devtools`.
- **Cualquier otra página:** Incluya un atributo como `data-source-loc="src/SaveBar.tsx:8"` en el elemento o en un elemento que lo contenga.

El archivo debe estar en la carpeta de la pestaña de navegador, y no en `node_modules`. El signo `≈` delante del archivo significa que la línea puede estar desactualizada.

## Si algo sale mal {#if-something-goes-wrong}

- **El cuadro no muestra ninguna línea de código fuente:** La página no es una compilación de desarrollo, o su framework [necesita un plugin](#when-the-source-line-appears). El agente puede encontrar igualmente el elemento por su nombre y su HTML.
- **La página no se abre:** Asegúrese de que el servidor de desarrollo se ejecute en la misma máquina que el navegador. Deje vacío el campo **URL** y haga clic en **Open** para ver los servidores de esa máquina.
- **La página ignora sus clics:** La controla un agente. Haga clic en **Take Control**.

## Siguientes pasos {#next-steps}

- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): lea la corrección antes de confirmar los cambios.
- [Pestañas de navegador](/docs/workspace/browser/): inicie sesión, pruebe una vista de teléfono y grabe una pestaña.
