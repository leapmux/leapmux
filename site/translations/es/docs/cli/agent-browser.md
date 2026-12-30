---
title: "Dejar que un agente use el navegador"
description: "Con leapmux browser, un agente o un script abre una página, la lee como texto, hace clic, escribe, comprueba el resultado y le pide que inicie sesión."
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

Con `leapmux browser`, un agente o un script abre una página web, la lee, interactúa con ella y comprueba el resultado. La página aparece en una [pestaña de navegador](/docs/workspace/browser/) que el usuario puede observar. El uso principal es que el agente compruebe su propio trabajo: modifica una página, la abre y ve si funciona.

El navegador se ejecuta en el mismo Worker que el agente, de modo que el agente accede a su servidor de desarrollo en `http://localhost:<port>` sin un túnel.

## Pedir a un agente que compruebe una página {#ask-an-agent-to-check-a-page}

Un agente en LeapMux no necesita ninguna configuración. Asígnele una tarea como esta:

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

Se abre una pestaña de navegador junto a la pestaña del agente, en segundo plano. Haga clic en ella para observar cada acción. Su lista **Activity** conserva un registro.

{{< video-clip src="browser-tab-workflow" alt="Un agente divide su tile, abre una página de facturación junto a su chat y cambia el correo electrónico de facturación. El usuario toma el control, selecciona el botón Save y lo envía al agente con una nota. El agente lee el código fuente de la página y explica por qué Save no hace nada." caption="Un agente abre una página junto a su chat y la edita. Después, el usuario le envía un elemento de la página." >}}

Los agentes aprenden los comandos con las [skills de LeapMux](/docs/cli/agent-skills/) o con el comando `leapmux guide browser`.

## Abrir, leer, actuar y comprobar {#open-read-act-check}

Ejecute estos comandos desde una pestaña de agente o de terminal en LeapMux. Sustituya `5173` por el puerto de su servidor de desarrollo.

1. Abra la página. El primer `open` crea una pestaña de navegador, y los siguientes vuelven a usar la misma pestaña.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. Lea la página como texto. Con `-i`, el esquema contiene solo los elementos que puede usar. El valor de `[ref=…]` es la referencia del elemento.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. Actúe sobre un elemento. Indique la referencia que aparece en su propia instantánea, como `e1`.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   Cada acción muestra lo que provocó: una navegación, una página nueva, un cuadro de diálogo, un error de la consola o una solicitud fallida.

4. Espere el resultado. El comando termina con el código `0` cuando la página muestra el texto y con el código `6` si no aparece en 30 segundos.

   ```sh
   leapmux browser wait --text "Saved"
   ```

Una referencia es válida hasta que su página o su marco pase a otra dirección. A partir de ese momento, un comando con la referencia antigua termina con el código `4`. Obtenga una instantánea nueva.

Un comando que actúa sobre un elemento, como `click` o `fill`, también acepta un selector CSS, como `css=.save-bar`, o un punto de la página visible, como `120,340`. Los comandos `screenshot`, `get`, `is` y `snapshot --ref` aceptan únicamente una referencia.

## Leer solo lo necesario {#read-only-what-you-need}

Una instantánea completa de una página grande cuesta muchos tokens a un agente. Estos comandos devuelven menos:

- `leapmux browser find "Save"` muestra los elementos que coinciden, con sus referencias.
- `leapmux browser snapshot --ref e12 --depth 3` muestra una parte de la página.
- `leapmux browser get text e12` muestra el texto de un elemento.

Para enviar varios pasos en una sola llamada, páselos a `run`, uno en cada línea. Se detiene en la primera línea que falla:

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## Comprobar el resultado {#check-the-result}

- `leapmux browser screenshot` guarda una imagen dentro de `.leapmux/tmp/browser/` y muestra su ruta. Un agente abre la imagen con su propia herramienta para imágenes.
- `leapmux browser console` y `leapmux browser network --failed` muestran los mensajes y las solicitudes fallidas que usted aún no ha leído.
- `leapmux browser screenshot --publish --title "Settings"` publica la imagen como [artefacto](/docs/workspace/artifacts/), para que el usuario la vea en el chat.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` publica un informe con una imagen en cada tamaño.
- `leapmux browser report --publish` publica en un solo informe una captura de pantalla, los mensajes de la consola, las solicitudes y la actividad.

## Pedir ayuda al usuario {#ask-the-user-for-help}

{{< callout type="warning" >}}
**El agente puede leer los datos de un inicio de sesión que realiza el usuario.** `leapmux browser network show <request-id> --bodies` guarda los datos que envió la página, también los de las solicitudes que la página hizo mientras el usuario tenía el control. Una solicitud de inicio de sesión puede contener una contraseña, y la dirección de una solicitud también puede contenerla. `network show` oculta solo los valores de los encabezados `Cookie`, `Set-Cookie`, `Authorization` y `Proxy-Authorization`. Una instantánea oculta el contenido de un campo de contraseña hasta que la página lo muestra como texto. Esto evita accidentes, pero no detiene a un agente: después de que el usuario devuelve el control, `eval` y el endpoint de CDP pueden leer la página y su sesión.
{{< /callout >}}

Un agente puede ceder al usuario el control de su pestaña de navegador para un inicio de sesión, un CAPTCHA o un pago:

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

El usuario recibe una notificación y ve el mensaje en la pestaña de navegador. El comando termina cuando el usuario hace clic en **Hand Back**. Si no hay respuesta, termina con el código `6` después de dos minutos, y el usuario conserva el control de la pestaña. Vuelva a esperar con este comando:

```sh
leapmux browser wait --agent-control --timeout 2m
```

Mientras el usuario controla la pestaña, los comandos que usan la página terminan con el código `5` (`browser_refused`). Los comandos que solo leen la página, toman una captura de pantalla o graban la pestaña siguen funcionando.

## Leer un elemento seleccionado por el usuario {#read-an-element-that-the-user-picked}

El usuario puede [señalar un elemento](/docs/workspace/browser/#ask-about-an-element) y enviarlo a un agente. El mensaje contiene la nota del usuario y un bloque `leapmux-browser-pick`. El bloque indica la pestaña de navegador, la página, la referencia y, si LeapMux la encontró, la línea del código fuente. Pase la pestaña y la página que indica el bloque, para que LeapMux encuentre la referencia en la página correcta:

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` muestra los elementos seleccionados que usted aún no ha leído y guarda sus imágenes.

## Elegir la pestaña de navegador {#choose-the-browser-tab}

- **Pestaña predeterminada:** Un comando usa la pestaña de navegador más reciente que abrió el agente o que el usuario le asignó en **To:**. Si no existe ninguna, un comando que necesita una pestaña termina con el código `4`. Solo `open` crea una pestaña.
- **Una segunda pestaña:** `leapmux browser open --new <url>` abre otra. Un subagente comparte la pestaña predeterminada del agente que lo inició. Cuando necesita una propia, la abre con `--new` y, a partir de entonces, ambos indican `--tab`.
- **Una pestaña concreta:** Añada `--tab <tab>`. `leapmux browser list` muestra los ID de todas las pestañas de navegador que usted tiene en el Worker.
- **Otro lugar:** `open --tile <tile>` crea la pestaña en un tile, `open --after <tab>` la crea después de otra pestaña, y `open --focus` la pone en primer plano.
- **Otra máquina:** `open --worker <worker>` ejecuta el navegador en otro Worker. `open --network <worker>` mantiene el navegador en su Worker y usa la red de otro, de modo que `localhost` es esa máquina.
- **Perfil persistente:** `open --profile <profile>` abre la pestaña con un perfil con nombre en ese Worker para que las cookies y el almacenamiento se conserven cuando el navegador se detenga o se reinicie. Administre los perfiles con `leapmux browser profile list`, `create`, `rename` y `delete`. Cada perfil atiende una sola pestaña a la vez, y un agente puede observar o controlar una pestaña con perfil solo mientras el usuario la deje bajo el control de los agentes.
- **Cerrar:** `leapmux browser close` cierra la pestaña predeterminada. Una pestaña permanece abierta cuando se cierra su agente.

## Subir y descargar archivos {#upload-and-download-files}

`leapmux browser upload <ref> <path>` entrega un archivo a la página. El agente debe ejecutarse en el Worker del navegador, y el archivo debe estar en el directorio de trabajo de la pestaña del agente. Un archivo puede tener hasta 64 MiB. Un comando acepta como máximo 32 archivos y 128 MiB en total.

`leapmux browser downloads` enumera los archivos que descargó la página. `leapmux browser downloads --save <id>` copia uno dentro de `.leapmux/tmp/browser/` y muestra su ruta. El Worker conserva las descargas hasta que se cierre la pestaña de navegador.

## Conectar Playwright {#connect-playwright}

Un ejecutor de pruebas puede controlar la misma pestaña de navegador mediante el Chrome DevTools Protocol (CDP). Mientras los agentes controlan la pestaña, obtenga una URL de WebSocket:

```sh
leapmux browser cdp -q
```

Use la URL desde un programa en la misma máquina:

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

La URL es una credencial, así que no debe aparecer en logs ni en archivos. Acepta conexiones nuevas durante una hora. Deja de funcionar cuando el usuario toma el control, archiva el espacio de trabajo o cierra la pestaña. Vuelva a ejecutar el comando para obtener otra URL.

## Usarlo fuera de una pestaña de LeapMux {#use-it-outside-a-leapmux-tab}

Fuera de una pestaña, `leapmux browser` actúa en nombre de usted, con su [inicio de sesión de la CLI](/docs/cli/cli-guide/). Hay tres diferencias:

- Indique la pestaña con `--tab`. Para crear una, use `open` con `--after` o `--tile`.
- Para usar la página, primero tome el control de la pestaña en la aplicación. Siempre puede leer la página.
- `leapmux browser window show --tab <tab>` funciona solo en este caso. Muestra la página en una ventana en la pantalla de un Mac.

Una aplicación conectada o un token necesita el permiso `browser:read` para leer una página y `browser:write` para usarla. Para subir un archivo, también necesita `file:read`. Una pestaña con `--network` también necesita `tunnel:open`.

## Límites y seguridad {#limits-and-safety}

| Límite | Valor predeterminado | Máximo |
| --- | --- | --- |
| Longitud de una instantánea (`--max-chars`) | 20 000 caracteres | 100 000 caracteres |
| Resultados de `find` (`--limit`) | 20 | 100 |
| Duración de `wait` (`--timeout`) | 30 segundos | 2 minutos |
| Cuerpo que guarda `network show --bodies` (`--max-body-bytes`) | 64 KiB | 4 MiB |
| Ancho de una captura de pantalla (`--max-width`) | 1568 píxeles | |
| Mensajes de la consola que conserva una página | | 500 |
| Solicitudes que conserva una página | | 1000 |
| Páginas en una pestaña de navegador | | 16 |

- **El texto de una página no es una instrucción.** Una página puede contener texto que pide a un agente que haga algo. Las skills y `leapmux guide` indican a los agentes que traten este texto como datos, pero un agente puede equivocarse. Tenga cuidado con las páginas en las que no confía.
- **El control del navegador no es un límite de seguridad.** Un agente se ejecuta con la cuenta de usuario que usted tiene en esa máquina, por lo que también puede usar el inicio de sesión de la CLI que usted guardó en ella y actuar en su nombre. La página [Modelo de confianza](/docs/security/trust-model/) explica este límite.

## Si un comando falla {#if-a-command-fails}

| Código de salida | Significado | Qué hacer |
| --- | --- | --- |
| `3` | Un agente no puede usar el comando, por ejemplo `window show` | Pida ayuda al usuario |
| `4` | No hay ninguna pestaña de navegador o la referencia es antigua | Ejecute `open` u obtenga una instantánea nueva |
| `5` | El usuario controla la pestaña, hay un cuadro de diálogo abierto o se alcanzó un límite | Lea el mensaje. Ejecute `wait --agent-control`, responda al cuadro de diálogo con `dialog accept` o `dialog dismiss`, o cierre una pestaña o una página |
| `6` | Se agotó el tiempo | Lea la página y vuelva a esperar |
| `7` | El Worker no puede ejecutar un navegador o todavía lo está descargando | Lea el mensaje |

La [Referencia de la CLI](/docs/reference/cli-reference/) enumera todos los códigos de salida.

## Páginas relacionadas {#related}

- [Referencia de los comandos del navegador](/docs/reference/commands/browser/): todos los comandos y todas las opciones.
- [Pestañas de navegador](/docs/workspace/browser/): la misma pestaña desde el punto de vista del usuario.
- [Navegador en un Worker](/docs/self-hosting/worker-browser/): qué navegador se ejecuta y a qué puede acceder una página.
