---
title: "Permisos y aprobaciones"
description: "Conozca qué hace un agente nuevo sin preguntarle, ajuste la frecuencia con que pregunta y responda a sus solicitudes de aprobación, sus preguntas y sus planes."
type: docs
weight: 5
source_blob: 46a7b8cda294288a9148436b1d2af629da1eec94
---

Un agente le pregunta antes de hacer algo que su modo de permisos no permite. Esta página explica qué hace un agente nuevo sin preguntar, cómo cambiarlo y cómo responder al agente.

{{< callout type="warning" >}}
Un worktree separa archivos. No es un sandbox (entorno aislado). Un agente se ejecuta con la misma cuenta del sistema operativo que usted. Cuando no pregunta y no tiene un sandbox propio, puede leer, modificar y enviar todo lo que usted puede.
{{< /callout >}}

## Valores predeterminados de inicio {#launch-defaults}

Abra **Preferences → Agents** para elegir el agente, el modelo, el nivel de esfuerzo y los permisos predeterminados para los agentes nuevos en todas sus máquinas bajo **Launch defaults**:

| Fila | Valor predeterminado | Se aplica a |
| --- | --- | --- |
| **New agent tabs** | Permisos **Smart** | Agentes que usted abre en el lanzador o con `leapmux agent open` |
| **Agents that an agent opens** | Permisos **Smart** | Agentes hijos y revisores que abre otro agente |
| **New automations** | Permisos **Smart** | La selección inicial en el formulario **New Automation**. Las automatizaciones existentes mantienen sus propios ajustes. |

Cuando dos o más Workers están en línea, **Models from** le permite inspeccionar los agentes y modelos instalados en otro Worker sin salir de Preferencias. Cada fila le permite elegir un agente y un modelo opcionales (déjelo en **Not set** para mantener el agente que usó más recientemente), un nivel de esfuerzo opcional una vez elegido un agente, y los permisos (**Agent’s Default**, **Smart** o **Bypass**).

Cuando LeapMux abre un agente nuevo, resuelve cada ajuste en este orden:

1. Una elección explícita que usted haga en el lanzador, en el formulario de automatización o en la línea de comandos (`--provider`, `--model`, `--effort` o `--permissions`).
2. Los ajustes del agente seleccionado en el [rol](/docs/workspace/shared-memory/#give-an-agent-a-role), si ese agente los establece.
3. La fila correspondiente de **Launch defaults**. Si el agente predeterminado no está instalado en el Worker de destino, LeapMux usa otro agente disponible y mantiene los permisos de la fila. Si un modelo o nivel de esfuerzo guardado no está disponible en ese Worker, LeapMux lo omite sin errores.
4. El modelo, el nivel de esfuerzo y el modo predeterminados propios del agente, incluso cuando se elige **Smart** para un agente que no tiene modo **Smart**.

LeapMux nunca selecciona **Bypass permissions** automáticamente. Inicia un agente con **Bypass permissions** solo cuando usted selecciona **Bypass** en **Launch defaults**, en un rol (incluido uno en `.leapmux/conf/roles.yaml`; consulte [Modelo de confianza](/docs/security/trust-model/#content-that-you-did-not-write)), en el lanzador o en un comando. Un agente puede cambiar **Launch defaults** con `leapmux agent defaults`. El cambio se aplica de inmediato y añade una tarjeta **Changed Launch Defaults** en [Pestañas que requieren su atención](/docs/workspace/attention/), donde usted puede inspeccionar el diff, restaurar cualquier versión anterior durante {{< duration account-store-retention >}} o descartar la tarjeta. Las tarjetas que seleccionan **Bypass** o un agente que trabaja sin preguntar muestran una advertencia ámbar en la barra lateral y en **Review…**.

## Qué puede hacer un agente nuevo {#what-a-new-agent-can-do}

Con **Smart** seleccionado (el valor predeterminado), cada agente que ofrece un modo **Smart** se inicia en ese modo. Con **Agent’s Default**, o cuando un agente no tiene modo **Smart**, se inicia en su modo predeterminado propio. Aun así, dos agentes trabajan sin preguntar: Pi, siempre, y OpenCode, hasta que usted cambie **Permissions** a **Ask Before Changes** o escriba reglas que obliguen a preguntar.

{{< agent-start-modes >}}

Si su instalación de Claude Code, Antigravity CLI o GitHub Copilot rechaza el modo **Smart**, el agente vuelve a su modo predeterminado propio, que le pregunta con más frecuencia. Una [sesión reanudada](/docs/agents/restart-and-fork/#resume-an-old-session) también puede iniciarse en otro modo.

## Elegir cuánto pregunta el agente {#choose-how-much-the-agent-asks}

Cada agente da sus propios nombres a sus modos. LeapMux añade dos accesos directos, que se llaman igual en todos los agentes que tienen un modo de ese tipo: **Smart permissions** y **Bypass permissions**.

| Opción | Qué se ejecuta sin preguntar | Cuándo usarla |
| --- | --- | --- |
| Un modo que pregunta, como **Default** o **Manual** | Lo que permiten las reglas del agente | Si quiere ver cada acción arriesgada. |
| **Smart permissions** | Lo que una comprobación de seguridad del agente considera seguro | Si quiere menos solicitudes. |
| **Bypass permissions** | Todo | Si el agente trabaja en un contenedor o en una máquina que puede permitirse perder. |
| Modo Plan | La lectura de archivos y la redacción de un plan | Si quiere ver el plan antes de que el agente modifique archivos. |

- No todos los agentes tienen **Smart permissions**. La [matriz de funciones](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut) muestra cuáles lo tienen. La comprobación forma parte del agente. A menudo usa un modelo, que puede equivocarse y puede consumir tokens.
- **Bypass permissions** está disponible para todos los agentes excepto Pi. Algunos agentes siguen aplicando sus propias reglas de denegación.
- El modo Plan no está disponible para Muse Code. En Antigravity CLI, no bloquea los cambios en los archivos.

{{< callout type="warning" >}}
**Bypass permissions** permanece activo hasta que usted salga de él. Mientras tanto, el agente puede eliminar archivos y ejecutar cualquier comando sin preguntar.
{{< /callout >}}

### Cambiar el modo {#change-the-mode}

- **Antes del inicio:** Seleccione el modo debajo del campo de mensaje del lanzador. Si no ve ningún modo allí, abra **More Agent Options** (**…**). Este menú también contiene **Smart permissions** y **Bypass permissions**.
- **Durante una sesión:** Seleccione el modo en la barra de estado situada debajo del composer, o abra el menú **+**.
- **Modo Plan:** Selecciónelo como los demás modos, o presione `Shift+Tab` en el composer. La combinación no funciona con Qoder CLI, Hermes ni Pi. En Hermes, escriba `/plan` y la tarea. Pi necesita una [extensión](/agents/pi/) para su comando `/plan`.

En algunos agentes, el modo indica solo cómo trabaja el agente, y un segundo ajuste decide cuándo pregunta. La [tabla de los modos iniciales](#what-a-new-agent-can-do) muestra este ajuste después del modo, como **Approvals** en Grok Build. Lo encontrará en el menú **…** del lanzador, y en el menú **+** durante una sesión. La barra de estado muestra solo el modo, por lo que no le indica si **Bypass permissions** está activo en un agente de este tipo.

Para salir de **Bypass permissions**, cambie el ajuste que decide cuándo pregunta el agente. En la mayoría de los agentes, ese ajuste es el modo. En un agente con un segundo ajuste, no basta con cambiar el modo: cambie el segundo ajuste. En Codex, cambie **Approval Policy** y también **Permissions**.

## Responder a una solicitud de aprobación {#answer-an-approval-prompt}

La solicitud **Permission required** aparece encima del composer, con el comando o el cambio que el agente quiere realizar. El agente espera su respuesta.

- Para permitir la acción, haga clic en **Allow**. Si la solicitud ofrece **Once**, **Session** o un período más largo, seleccione primero cuánto dura su aprobación. El agente puede guardar una aprobación más larga como regla en su propia configuración.
- Para rechazar la acción, haga clic en **Deny**. La mayoría de los agentes continúan sin ella. GitHub Copilot, Grok Build y OpenCode, en cambio, terminan su turno.
- Para rechazarla e indicar por qué, escriba el motivo en el composer o adjunte un archivo, y haga clic en **Send Feedback**. El agente lee el motivo y continúa.
- Si prefiere detener el turno, haga clic en el botón cuadrado **Interrupt** de la esquina de la solicitud.

Mientras la [memoria compartida](/docs/workspace/shared-memory/) está activada, el propio LeapMux permite los comandos con los que un agente lee la memoria y modifica sus entradas, como `leapmux memory create`. Para una [automatización de ordenación de la memoria](/docs/workspace/shared-memory/#tidy-up-regularly) o cuando usted los ejecuta manualmente, LeapMux también permite `leapmux memory check` y `leapmux memory tidy-next`. Para estos comandos no aparece ninguna solicitud, siempre que cada comando vaya solo, sin una tubería, una variable, la opción `--file` ni un segundo comando. Los comandos que modifican roles, instrucciones, ajustes de la memoria o valores predeterminados de inicio no se aprueban automáticamente, por lo que un agente en modo **Smart** sigue pidiendo primero permiso de shell. En cambio, cuando el agente está en una máquina Windows, siguen apareciendo todas las solicitudes.

Junto a estos botones, muchas solicitudes muestran un signo menos, **Smart** y **Bypass**. **Smart** y **Bypass** cambian el modo de la sesión al mismo tiempo que se concede su aprobación. El signo menos (**Unchanged**) mantiene el modo.

Si un agente no ofrece ninguna forma de rechazar una acción, LeapMux muestra **Cancel**. Este botón rechaza la acción y termina el turno.

LeapMux [guarda cada archivo](/docs/agents/chat/#how-an-agent-reads-a-pdf) de un rechazo o de una respuesta en la máquina del agente y le indica la ruta al agente.

### Responder desde la barra lateral {#answer-from-the-sidebar}

La [lista situada debajo de **Workspaces**](/docs/workspace/attention/) muestra las solicitudes de todos sus agentes, cada una con el comando o el archivo correspondiente. Debajo de un comando o de un archivo, la lista también muestra los demás argumentos de la solicitud, como un límite de tiempo, y la carpeta de la solicitud cuando no es la del agente. Hermes envía también el motivo de su solicitud. Cuando el motivo aporta información sobre el comando, la lista lo muestra como una frase debajo del comando. En caso contrario, solo lo muestra el cuadro de diálogo de **Review…**. No necesita abrir la pestaña.

- **Allow** permite solo esta acción y nunca concede ninguno de los permisos duraderos que ofrece el chat. Aun así, algunas aprobaciones duran más que la solicitud correspondiente. Por ejemplo, un agente recuerda una carpeta en la que usted confía, y Codex conserva un permiso adicional hasta el final del turno. En ese caso, el texto que aparece encima del botón lo indica, por ejemplo con “Allow holds for this turn.” (la aprobación vale para este turno).
- La flecha situada junto a **Allow** abre un menú con **Allow and Use Smart Permissions** y **Allow and Use Bypass Permissions**. Ambas opciones permiten la acción y, después, cambian el modo de la sesión. El menú muestra solo los modos que el agente tiene y que todavía no usa.
- **Review…** aparece en lugar de **Allow** cuando usted debe ver más antes de decidir. Este botón abre un cuadro de diálogo con todo el contenido, y con **Deny** y **Allow** debajo. Esto ocurre en tres casos:
  - La lista no puede mostrar el texto completo. Gracias a este botón, usted nunca permite un comando del que ha visto solo una parte. En una barra lateral más ancha caben comandos más largos.
  - El agente quiere modificar un archivo. La lista muestra solo la ruta y el número de líneas modificadas, y el cuadro de diálogo muestra el cambio en sí.
  - LeapMux no conoce todos los argumentos de la solicitud. En ese caso, el cuadro de diálogo lo indica, y **Open Chat** abre el chat.
- **Deny** rechaza la acción. Cuando el rechazo también termina el turno, el botón es **Deny & Stop**. Si quiere que el agente continúe, haga clic en el elemento, rechace la acción en el chat e indique el motivo.

La lista y el cuadro de diálogo muestran cada carácter invisible con un símbolo, como `\u{200b}`. En un comando, una ruta, un argumento y el texto de un archivo de código, esto se aplica también a los espacios que un shell no trata como tales, por ejemplo un espacio de no separación (`\u{a0}`).

El cuadro de diálogo muestra el cambio tal como lo envió el agente. Es posible que el archivo del disco ya sea distinto. Algunas herramientas envían solo la ruta del archivo. En ese caso, el cuadro de diálogo avisa de que LeapMux no puede mostrar el cambio. En el chat puede ver lo que el agente hizo antes.

Un botón está desactivado cuando la solicitud no ofrece esa respuesta, o cuando usted debe leer la solicitud completa para elegir. En ese caso, haga clic en el elemento de la lista y responda en el chat.
## Responder a una pregunta {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Una pregunta de un agente con tres opciones, un campo con el texto Type a custom answer y los botones Stop, Use Recommended y Submit" caption="Seleccione una opción o escriba su propia respuesta." >}}

Seleccione una opción, escriba una respuesta en el composer o adjunte un archivo, y haga clic en **Submit**. Si una pregunta admite una sola opción, su texto o su archivo sustituye a la opción. Si admite varias opciones, el agente recibe su texto y sus archivos junto con ellas.

- **Use Recommended** responde a cada pregunta pendiente con “Go with the recommended option.” (elija la opción recomendada). Si una pregunta no admite texto, el botón selecciona las opciones que el agente marcó como recomendadas. Si el agente no marcó ninguna, el botón está desactivado.
- **Stop** rechaza la pregunta sin responderla.

Algunas preguntas no detienen al agente. En ese caso, una línea situada encima del composer indica que el agente hizo una pregunta. Haga clic en **Answer** cuando quiera responder. **Skip** cierra la pregunta sin responderla.

## Aprobar un plan {#approve-a-plan}

En el modo Plan, el agente escribe un plan y le pide su aprobación con **Plan ready for review**.

1. Lea el plan en el chat.
2. Seleccione los permisos situados junto a los botones. Se aplican al trabajo posterior a su aprobación:
   - **Smart** ya está seleccionado cuando el agente lo ofrece. En ese caso, la sesión continúa con **Smart permissions**.
   - **Bypass** ejecuta todo sin preguntar.
   - El signo menos (**Unchanged**) selecciona el modo que usa el agente después de un plan:
     - Claude Code vuelve al modo anterior al plan, incluso cuando es **Bypass permissions**. Si se inició en el modo Plan, vuelve a **Default**, que le pregunta a usted.
     - Codex, GitHub Copilot y Oh My Pi mantienen los permisos que tienen en ese momento, incluso cuando son **Bypass permissions**.
     - Antigravity CLI usa **Default**, que pregunta antes de modificar archivos y ejecutar comandos.
     - Devin usa **Code**, que modifica archivos en la carpeta y pregunta antes de ejecutar comandos o hacer cambios fuera de ella.
     - ZCode usa **Build**, que modifica archivos, ejecuta comandos y pregunta antes de realizar acciones arriesgadas.
     - Qoder CLI usa **Accept Edits**, que modifica archivos sin preguntar.
   - Grok Build, DeepSeek Harness y Pi no muestran estas opciones. Continúan con los permisos que tienen en ese momento.
3. Para iniciar el trabajo con un contexto vacío que contenga solo el plan, active **Clear Context**. El número situado al lado muestra qué parte del contexto está ocupada ahora.
4. Haga clic en **Approve**. Para cambiar el plan, escriba en el composer qué es incorrecto o adjunte un archivo, y haga clic en **Send Feedback**. **Reject** rechaza el plan sin indicar un motivo. En ambos casos, el agente permanece en el modo Plan.

OpenCode, Command Code y Hermes escriben un plan y no piden aprobación. En OpenCode y Command Code, cambie usted el modo para iniciar el trabajo.

## Dar a un agente una contraseña o una clave {#give-an-agent-a-password-or-a-key}

Algunos agentes pueden pedir un secreto, como la contraseña de `sudo` que Hermes necesita para un comando. El campo oculta el valor hasta que usted haga clic en **Show Value**.

- Su navegador conserva el valor solo hasta que usted lo envíe o recargue la página.
- LeapMux envía el valor al agente una sola vez y no lo almacena. El chat muestra **Secret sent**.
- LeapMux no controla lo que el agente hace con el valor.

Nunca envíe una contraseña como un mensaje normal. El chat conserva todos los mensajes.

## Usar la línea de comandos {#use-the-command-line}

Inicie un agente con un preajuste, o cambie el preajuste de un agente en ejecución:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` falla cuando el agente no tiene ese preajuste, y `--permissions default` usa el modo predeterminado propio del agente. Sin `--provider`, `--model`, `--effort` ni `--permissions`, `leapmux agent open` usa sus valores predeterminados de inicio (`leapmux agent defaults`). `leapmux agent providers` enumera los preajustes de cada agente.

Responda a un agente desde una terminal o desde un script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` muestra cada solicitud completa, incluidos los comandos largos y las modificaciones de archivos.

Para permitir una acción y cambiar después el modo de la sesión, añada el preajuste:

```sh
leapmux agent approve <agent> --permissions smart
```

Un agente no puede aprobar sus propias solicitudes ni cambiar sus propios permisos. Tampoco pueden hacerlo por él las terminales ni los agentes que ese agente haya abierto. En cambio, un agente sí puede hacer ambas cosas por otro agente que no sea el que lo abrió. También puede abrir otro agente con permisos más amplios que los propios, y la página [Modelo de confianza](/docs/security/trust-model/#what-an-agent-can-reach) explica cómo puede usted rechazarlo. Para las preguntas y los secretos, use [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer). Este comando pide el secreto de forma interactiva sin mostrarlo, y rechaza un secreto escrito en el propio comando.

## Si algo sale mal {#if-something-goes-wrong}

- **LeapMux no envía su aprobación con Clear Context:** LeapMux no pudo leer el plan del agente, y un contexto nuevo no contendría el plan. Desactive **Clear Context** y apruebe el plan de nuevo.
- **Falta Smart permissions:** Su agente no ofrece este modo, o bien no lo permiten su cuenta o el administrador de la cuenta.
- **El agente no continúa y usted no ve ninguna solicitud:** Es posible que otro agente o un subagente espere su respuesta. La barra lateral enumera las pestañas que requieren su atención. Consulte [Pestañas que requieren su atención](/docs/workspace/attention/).
- **macOS pide acceso a una carpeta:** Esta pregunta procede de macOS y no del agente. La página [Instalar LeapMux](/docs/getting-started/installation/) explica cómo responder una sola vez.

## Páginas relacionadas {#related}

- [Chatear con un agente](/docs/agents/chat/): detenga un agente y cambie sus demás ajustes.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): dé a cada agente su propia copia de los archivos.
- [Matriz de funciones](/docs/reference/agent-feature-matrix/): aprobaciones, preguntas y modo Plan de cada agente.
