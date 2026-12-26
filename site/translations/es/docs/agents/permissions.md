---
title: "Permisos y aprobaciones"
description: "Conozca qué hace un agente nuevo sin preguntarle, ajuste la frecuencia con que pregunta y responda a sus solicitudes de aprobación, sus preguntas y sus planes."
type: docs
weight: 4
source_blob: 746d53e5fa7095ee148db21da6410820d50881a9
---

Un agente le pregunta antes de hacer algo que su modo de permisos no permite. Esta página explica qué hace un agente nuevo sin preguntar, cómo cambiarlo y cómo responder al agente.

{{< callout type="warning" >}}
Un worktree separa archivos. No es un sandbox (entorno aislado). Un agente se ejecuta con la misma cuenta del sistema operativo que usted. Cuando no pregunta y no tiene un sandbox propio, puede leer, modificar y enviar todo lo que usted puede.
{{< /callout >}}

## Qué puede hacer un agente nuevo {#what-a-new-agent-can-do}

Un agente nuevo se inicia en uno de estos modos, a menos que usted elija otro. LeapMux nunca selecciona **Bypass permissions** automáticamente. Aun así, dos agentes trabajan sin preguntar: Pi, siempre, y OpenCode, hasta que usted cambie **Permissions** a **Ask Before Changes** o escriba reglas que obliguen a preguntar.

{{< agent-start-modes >}}

Si su instalación de Claude Code o de GitHub Copilot rechaza el modo de esta tabla, el agente se inicia con **Default** o **Manual**, que le preguntan con más frecuencia. Una [sesión reanudada](/docs/agents/restart-and-fork/#resume-an-old-session) también puede iniciarse en otro modo.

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
- El modo Plan no está disponible para Muse Code ni para Oh My Pi. En Antigravity CLI, no bloquea los cambios en los archivos.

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
- Para rechazar la acción, haga clic en **Deny**. El agente continúa sin ella.
- Para rechazarla e indicar por qué, escriba el motivo en el composer y haga clic en **Send Feedback**.
- Si prefiere detener el turno, haga clic en el botón cuadrado **Interrupt** de la esquina de la solicitud.

Mientras la [memoria compartida](/docs/workspace/shared-memory/) está activada, el propio LeapMux permite los comandos con los que un agente lee la memoria y modifica sus entradas, como `leapmux memory create`. Para estos comandos no aparece ninguna solicitud, siempre que cada comando vaya solo, sin una tubería, una variable, la opción `--file` ni un segundo comando. En cambio, cuando el agente está en una máquina Windows, siguen apareciendo todas las solicitudes. Las reglas de la memoria siguen determinando qué cambios requieren la intervención de usted.

Junto a estos botones, muchas solicitudes muestran un signo menos, **Smart** y **Bypass**. **Smart** y **Bypass** cambian el modo de la sesión al mismo tiempo que se concede su aprobación. El signo menos (**Unchanged**) mantiene el modo.

Si un agente no ofrece ninguna forma de rechazar una acción, LeapMux muestra **Cancel**. Este botón rechaza la acción y termina el turno.

### Responder desde la barra lateral {#answer-from-the-sidebar}

La [lista situada debajo de **Workspaces**](/docs/workspace/attention/) muestra las solicitudes de todos sus agentes, cada una con el comando o el archivo correspondiente. No necesita abrir la pestaña.

- **Allow** permite solo esta acción. Nunca concede una aprobación que dure más.
- La flecha situada junto a **Allow** abre un menú con **Allow and Use Smart Permissions** y **Allow and Use Bypass Permissions**. Ambas opciones permiten la acción y, después, cambian el modo de la sesión. El menú muestra solo los modos que el agente tiene y que todavía no usa.
- **Deny** rechaza la acción. Cuando el rechazo también termina el turno, el botón es **Cancel**.

Un botón está desactivado cuando la solicitud no ofrece esa respuesta, o cuando usted debe leer la solicitud completa para elegir. En ese caso, haga clic en el elemento de la lista y responda en el chat.

## Responder a una pregunta {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Una pregunta de un agente con tres opciones, un campo con el texto Type a custom answer y los botones Stop, Use Recommended y Submit" caption="Seleccione una opción o escriba su propia respuesta." >}}

Seleccione una opción o escriba una respuesta en el composer, y haga clic en **Submit**. Si una pregunta admite una sola opción, su texto sustituye a la opción. Si admite varias opciones, el agente recibe su texto junto con ellas.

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
     - Codex y GitHub Copilot mantienen los permisos que tienen en ese momento, incluso cuando son **Bypass permissions**.
     - Qoder CLI usa **Accept Edits**, que modifica archivos sin preguntar.
   - Grok Build, DeepSeek Harness y Pi no muestran estas opciones. Continúan con los permisos que tienen en ese momento.
3. Para iniciar el trabajo con un contexto vacío que contenga solo el plan, active **Clear Context**. El número situado al lado muestra qué parte del contexto está ocupada ahora.
4. Haga clic en **Approve**. Para cambiar el plan, escriba en el composer qué es incorrecto y haga clic en **Send Feedback**. **Reject** rechaza el plan sin indicar un motivo. En ambos casos, el agente permanece en el modo Plan.

OpenCode, Command Code y Hermes escriben un plan y no piden aprobación. En OpenCode y Command Code, cambie usted el modo para iniciar el trabajo.

## Dar a un agente una contraseña o una clave {#give-an-agent-a-password-or-a-key}

Algunos agentes pueden pedir un secreto, como la contraseña de `sudo` que Hermes necesita para un comando. El campo oculta el valor hasta que usted haga clic en **Show Value**.

- Su navegador conserva el valor solo hasta que usted lo envíe o recargue la página.
- LeapMux envía el valor al agente una sola vez y no lo almacena. El chat muestra **Secret sent**.
- LeapMux no controla lo que el agente hace con el valor.

Nunca envíe una contraseña como un mensaje normal. El chat conserva todos los mensajes.

OpenCode almacena los secretos que usted le da. Para verlos y eliminarlos, abra el menú **+** y seleccione **Stored Secrets…**.

## Usar la línea de comandos {#use-the-command-line}

Inicie un agente con un preajuste, o cambie el preajuste de un agente en ejecución:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` falla cuando el agente no tiene ese preajuste. En ese caso, `--prefer-permissions smart` de `leapmux agent open` inicia el agente en su modo normal. `leapmux agent providers` enumera los preajustes de cada agente.

Responda a un agente desde una terminal o desde un script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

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
