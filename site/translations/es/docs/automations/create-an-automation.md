---
title: "Crear una automatización"
description: "Cree una automatización en LeapMux: defina horarios o comprobaciones, añada retrasos aleatorios o condiciones, elija notificaciones y ejecútela con la CLI."
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

Cree una automatización para iniciar un agente o ejecutar un comando de terminal según un horario, tras una comprobación o mediante un webhook. También puede iniciar una ejecución manualmente.

## Antes de empezar {#before-you-begin}

Necesita lo siguiente:

- Una máquina (Worker) conectada. Para las ejecuciones de agente, instale el programa del agente e inicie sesión.
- Una carpeta de trabajo, o **Scratch** para crear una carpeta vacía nueva en cada ejecución.

## Crear una en la aplicación {#create-one-in-the-app}

1. Abra el menú **`⋯`** situado junto a **Workspaces** en la barra lateral izquierda y seleccione **New Automation…**, o ejecute **New Automation…** desde la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Escriba un nombre en **Name** para la automatización. Al guardarla, LeapMux crea un espacio de trabajo con ese nombre.
3. Debajo de **Starts on**, añada uno o más eventos:
   - **Time:** una programación horaria como `weekdays 09:00` o `0 */6 * * *`, una zona horaria, un retraso en **Start** y qué hacer si la máquina estuvo apagada (**Missed**).
   - **Check:** un comando y con qué frecuencia ejecutarlo. Consulte [Comprobaciones y condiciones](/docs/automations/checks/).
   - **Webhook:** un endpoint HTTPS que inicia una ejecución cuando un sistema externo notifica a LeapMux. Consulte [Iniciar desde un webhook](#start-from-a-webhook).
4. En **Each run starts**, seleccione **Agent** o **Terminal**. Seleccione la máquina, la carpeta y el modo de Git.
   - Para **Create New Worktree** y **Create New Branch**, escriba un prefijo en **Branch prefix**. Cada ejecución crea una rama única que comienza por ese prefijo de la rama.
   - Una ejecución de agente empieza con sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) para nuevas automatizaciones (agente, modelo, nivel de esfuerzo y permisos). Puede cambiarlos en el formulario.
   - Un rol puede proceder de su cuenta o de `.leapmux/conf/roles.yaml` en el repositorio. Cada ejecución lee `.leapmux/conf/roles.yaml` desde la carpeta de trabajo de la automatización, no desde el worktree nuevo que crea.
5. Especifique la tarea.
   - Para **Agent**, seleccione un rol, un agente y los permisos. Escriba las instrucciones en Markdown. Un comando de barra al principio de la instrucción no se ejecuta como comando.
   - Para **Terminal**, seleccione el shell y escriba el comando. El Worker lo ejecuta directamente con su cuenta del sistema operativo. El shell recibe el comando guardado, sin la salida de la comprobación ni el texto del webhook.
6. Haga clic en **Change…** junto a **Run Options** para configurar una condición, un límite de tiempo o las notificaciones.
7. Haga clic en **Create Automation**.

{{< screenshot src="automation-form" alt="El formulario de automatización con Name y los eventos de Starts on arriba, y Each run starts con la máquina, la carpeta, Scratch, el modo de Git, Branch prefix, Base branch y la instrucción abajo" caption="El formulario de automatización: Name y los eventos de Starts on arriba, y Each run starts abajo." >}}

Para editar una automatización más adelante, abra el menú **`⋯`** de su espacio de trabajo en la barra lateral y seleccione **Edit…**. LeapMux abre **Configuration** en la pestaña de la automatización. Para iniciar una ejecución de inmediato sin esperar a un evento, seleccione **Run Now** en el mismo menú. En una ejecución con agente, **Run Now with Text…** añade un mensaje.

## Combinar programaciones, comprobaciones y condiciones {#combine-schedules-checks-and-conditions}

Una automatización puede tener varios eventos debajo de **Starts on** y también un comando **Only if** debajo de **Run Options**.

| Qué necesita | Cómo escribirlo |
| --- | --- |
| Iniciar cuando se dispare cualquiera de varios eventos (**OR**) | Añada varios eventos debajo de **Starts on**. Cada evento inicia su propia ejecución. |
| Iniciar solo cuando dos comprobaciones o condiciones se cumplan a la vez (**AND**) | Combínelas con `&&` en un mismo comando de comprobación o en **Only if**. |

Con **Create New Worktree** o **Scratch**, distintos eventos de la misma automatización pueden ejecutarse en paralelo, mientras que un mismo evento nunca se superpone consigo mismo. En una carpeta compartida trabaja solo una ejecución a la vez. Consulte [Ejecuciones superpuestas](/docs/automations/runs/#overlapping-runs) para ver cómo se comportan las comprobaciones, las programaciones y **Run Now** mientras una ejecución está trabajando.

### Distribuir las ejecuciones con Start (retraso aleatorio) {#spread-runs-with-start-random-delay}

En un evento de horario, **Start** establece una ventana de retraso aleatorio tras la hora programada, como **Up to 15 Minutes Later**. LeapMux elige un momento al azar dentro de esa ventana para cada ejecución, de modo que las programaciones a la hora en punto no consulten todas a la vez a un servicio externo.

### Controlar las ejecuciones con Only if {#control-runs-with-only-if}

**Only if** es un comando que se ejecuta antes de cada ejecución programada o activada por una comprobación. El código de salida `0` permite que la ejecución se inicie, `1` la omite y `2` o superior indica un error.

- La condición se ejecuta antes de cada ejecución, así que en un evento de comprobación puede ejecutarse en cada intervalo.
- **Run Now** no consulta la condición. Inicia la ejecución directamente.
- La página [Comprobaciones y condiciones](/docs/automations/checks/) muestra cómo escribir un comando **Only if** sin ocultar errores.

## Iniciar desde un webhook {#start-from-a-webhook}

Un evento de webhook inicia una automatización cuando un script externo, un trabajo de CI o un servicio envía una solicitud HTTPS al Hub. Elija uno de estos dos modos:

| Modo | Permiso necesario | Cuerpo | Worker sin conexión |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | Solo vacío | Devuelve `503` |
| **Sealed Mailbox** | `automation:deposit` | Carga útil cifrada de extremo a extremo | En cola en el Hub hasta 24 horas |

{{< screenshot src="automation-webhook" alt="El formulario de automatización que muestra un evento Webhook con los modos Doorbell y Sealed Mailbox, la URL del endpoint, los controles del secreto de firma y el límite de frecuencia" caption="Configure un evento de webhook Doorbell o Sealed Mailbox dentro de Starts on." >}}

- **Doorbell:** Envía una notificación vacía para activar un Worker en línea. Úselo cuando la automatización lee por sí misma el estado más reciente (por ejemplo, ejecutando `gh` o `git fetch`).
- **Sealed Mailbox:** Cifra el cuerpo y los encabezados de la solicitud con la clave pública del Worker antes de enviarlos al Hub, de modo que el Hub almacena solo texto cifrado y pone en cola los eventos mientras el Worker está sin conexión. Cada buzón del Worker almacena hasta 256 eventos pendientes o 16 MiB.
- **Secreto de firma:** Cada evento de webhook de **Sealed Mailbox** puede verificar una firma HMAC-SHA256 en el Worker (los eventos Doorbell llevan un cuerpo vacío y no usan secretos de firma). El Worker guarda el secreto fuera del YAML de la automatización. Adminístrelo en el formulario o con `leapmux automation webhook secret set`, `rotate` y `clear`.
- **Límites de frecuencia y eliminación de duplicados:** Configure **Max runs per hour** en el evento y envíe un encabezado con el ID de entrega del productor para evitar ejecuciones duplicadas en los reintentos. Inspeccione las entregas recientes con `leapmux automation webhook deliveries <automation>`.
- **Activar desde un script o un retransmisor:** Ejecute `leapmux automation fire` para un Doorbell, `leapmux automation fire --seal` para cifrar y depositar una carga útil, o `leapmux automation relay` junto a un productor de webhooks externo para sellar el cuerpo sin procesar y el encabezado de firma con la clave pública fijada del Worker y reenviarlos al buzón del Hub para su verificación en el Worker. Conéctese al Worker una vez mientras esté en línea para que la CLI fije la clave pública del Worker; después puede sellar eventos incluso mientras el Worker está sin conexión.

## Elegir Quiet o Tell Me {#choose-quiet-or-tell-me}

Debajo de **Run Options**, **When a run ends** controla qué ocurre cuando una ejecución termina sin problemas:

- **Quiet** (predeterminado): una ejecución terminada no aparece en [Pestañas que requieren su atención](/docs/workspace/attention/) ni reproduce el sonido de fin de turno. El agente aún puede notificarle mediante `leapmux notify`.
- **Tell Me**: una ejecución terminada aparece en **Tabs That Need You** y reproduce el sonido de fin de turno.

En ambos modos, las preguntas, las solicitudes de aprobación, los errores y las ejecuciones que alcanzan su límite de tiempo siguen llegando a usted. Consulte [Ejecuciones, limpieza y cambios hechos por agentes](/docs/automations/runs/#notifications-and-attention).

## Crear y probar desde la línea de comandos {#create-and-test-from-the-command-line}

Para una ejecución en terminal, use una sección `terminal` en lugar de `agent` e `instruction`. Este ejemplo ejecuta `git status` de lunes a viernes. Sustituya `/src/api` por la carpeta de su repositorio.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

Guarde el ejemplo como `ci-watch.yaml`. Cree la automatización e inicie una ejecución.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

Si su archivo incluye comprobaciones o una condición **Only if**, use `leapmux automation test --file ci-watch.yaml` para probarlas sin iniciar una ejecución.

Use `leapmux automation apply ci-watch.yaml` para actualizar una automatización existente desde el mismo archivo, o `leapmux automation export <automation>` para escribir una automatización existente en YAML. Un agente con la [skill `leapmux-automations`](/docs/cli/agent-skills/) también puede escribir, probar y guardar automatizaciones por usted.

Consulte los [comandos de automatización](/docs/reference/commands/automations/) para ver todos los comandos y opciones.

## Páginas relacionadas {#related}

- [Comprobaciones y condiciones](/docs/automations/checks/): códigos de salida, shells, límites de salida y ejemplos probados.
- [Ejecuciones, limpieza y cambios hechos por agentes](/docs/automations/runs/): ciclo de vida de una ejecución, limpieza de worktrees y restauración de cambios hechos por agentes.
- [Memoria compartida y roles](/docs/workspace/shared-memory/#tidy-up-regularly): cree una automatización que mantenga ordenada la memoria compartida.
