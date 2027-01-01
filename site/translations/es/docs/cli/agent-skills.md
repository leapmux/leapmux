---
title: "Agent Skills"
description: "Enseñe a sus agentes de programación a usar LeapMux: dividir una tarea entre varios agentes, pedir una segunda opinión, traspasar trabajo y publicar artefactos."
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Con las Agent Skills, un agente puede hacer en LeapMux lo que usted hace manualmente: iniciar otros agentes, esperarlos, responder a sus preguntas y combinar su trabajo. Una skill es un archivo de texto con instrucciones que un agente de programación lee cuando las necesita. LeapMux incluye ocho.

## Qué puede pedir {#what-you-can-ask-for}

Primero, siga los pasos de [Instalar las skills](#install-the-skills). Después, envíe un mensaje como estos a un agente en LeapMux:

| Qué quiere hacer | Mensaje | Qué ocurre |
| --- | --- | --- |
| Terminar antes una tarea grande | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | Cada agente recibe su propio worktree y se abre como pestaña hija. Su agente revisa y prueba el resultado combinado. |
| Obtener una segunda opinión | `/leapmux-review --role Reviewer Review the change on this branch against main` | Uno o más agentes de un [rol](/docs/workspace/shared-memory/#give-an-agent-a-role) o de otros proveedores de modelos leen el cambio (pase `--role <role>`, `--reviewers 2` o `--provider`). Su agente unifica los problemas señalados y comprueba cada uno. |
| Decidir una cuestión difícil | `/leapmux-council --role Architect Why does this test fail only on Linux?` | Dos o más agentes (los proveedores que usted indique, todos los agentes listos para usar de un rol hasta `--members <n>` o candidatos de distintos proveedores de modelos) examinan la cuestión al mismo tiempo. Su agente contrasta las respuestas con el código. |
| Continuar con otro agente | `/leapmux-handoff --provider codex Finish the tests` | Se abre un agente nuevo con un resumen del trabajo, y su agente se detiene. |
| Conservar un plan, un informe o una maqueta | `/leapmux-artifacts Write a migration plan` | El resultado se abre como [artefacto](/docs/workspace/artifacts/) con versiones. |
| Ejecutar tareas según un horario o cuando falle una comprobación | `/leapmux-automations Fix CI when main breaks` | Su agente escribe una automatización en YAML, prueba su comando de comprobación y la guarda en el Worker. |
| Aprender o reparar algo en LeapMux | `/leapmux-help Why is my machine offline?` | Su agente lee esta documentación y hace comprobaciones que no cambian nada. |

Cuando varios agentes trabajan juntos, cada uno puede mostrar un [estado junto al título de su pestaña](/docs/cli/inside-a-tab/#tell-the-user-what-happens) para indicar qué está haciendo. Las skills integradas borran estos estados temporales al final de cada turno. El contador de la pestaña del agente coordinador se refiere solo a la fase actual. Por ejemplo, `2/3 reviews` significa que dos de los tres revisores ya han entregado sus informes. El agente coordinador aún debe comprobar los problemas señalados.

La octava skill, `leapmux`, explica el comando `leapmux`. Las demás la usan, y un agente también la lee cuando usted pide otra cosa, como “Abra una terminal e inicie el servidor de desarrollo”.

- Si su agente no reconoce un mensaje que empieza por `/`, use palabras normales: “Use la skill leapmux-delegate para dividir esta tarea”.
- Los agentes que inicia una skill siguen sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) para **Agents that an agent opens** (permisos **Smart** de forma predeterminada), a menos que un rol elegido o una opción explícita los establezca.
- Cuando no indica ni `--provider` ni `--role`, `/leapmux-review` y `/leapmux-council` comprueban el texto **When to use it** de sus roles antes de recurrir a candidatos de distintos proveedores de modelos.
- Las skills usan el comando `leapmux`. No funcionan en el `.AppImage` de LeapMux Desktop, que no lo contiene.

Las páginas [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/) y [Obtener una segunda opinión](/docs/guides/second-opinion-review/) muestran ejemplos completos.

## Mostrar hitos en sus propias skills {#show-milestones-in-your-own-skills}

Indique al agente los hitos de la tarea. La [guía sobre el estado de la pestaña](/skills/leapmux/references/tab-status.md) explica cómo mostrarlos, incluso cuando una skill llama a otra o espera una aprobación. La CLI incluye la guía aunque nunca haya instalado las skills.

Puede añadir esta regla a las instrucciones del agente, por ejemplo, en `AGENTS.md`.

> Si un procedimiento o una tarea especifica qué hitos mostrar en la pestaña y la variable `LEAPMUX_CONTROL_SOCK` está definida y no está vacía, ejecute `leapmux guide tab-status` y siga las reglas sobre los hitos. Solo el agente que ejecuta la tarea en su propia pestaña informa del progreso.

A continuación, indique los hitos al agente en una skill o en la descripción de la tarea. En este ejemplo, la tarea consiste en publicar una versión.

> Use el rol `release` para informar del progreso. Muestre `Preparing` al 0 %. Muestre `Verifying` del 20 % al 80 % y calcule el porcentaje según el número de comprobaciones completadas. Muestre `Publishing` al 80 %. Muestre `Released` al 100 % solo cuando la publicación se haya completado correctamente.

El agente ejecuta los comandos de estado. El resultado final sigue visible en la pestaña hasta que alguien sustituya o borre la entrada, se cierre la pestaña o se detenga el Worker de esa pestaña.

## Instalar las skills {#install-the-skills}

Active el interruptor **Coding agents** en **Preferences → Developer Tools** para cada máquina que ejecuta agentes. La página [Configurar las herramientas de desarrollo](/docs/cli/developer-tools/) muestra los pasos y explica cómo reparar o eliminar las skills. Después, inicie un agente nuevo, porque un agente que ya está en ejecución no siempre lee las skills nuevas.

{{< screenshot src="preferences-agent-skills" alt="La página Developer Tools de Preferences, con los interruptores Terminal y Coding agents para una máquina" caption="El interruptor Coding agents instala todas las skills en esta máquina." >}}

### Instalar solo algunas {#install-only-some-of-them}

`leapmux skill install` ofrece más control:

```sh
# Dos skills, para todos sus proyectos
leapmux skill install leapmux-review leapmux

# Todas las skills, solo para el repositorio de la carpeta actual
leapmux skill install --all --scope project

# Todas las skills en otra máquina, con actualizaciones
leapmux skill install --all --worker name:build-box --auto-sync
```

LeapMux actualiza las copias de su carpeta personal al iniciarse cuando el interruptor **Coding agents** está activado para la máquina, o cuando usted las instaló con `--worker` y `--auto-sync`. En todos los demás casos, y siempre para un repositorio, vuelva a ejecutar el comando después de actualizar LeapMux. `leapmux skill status` muestra qué copias son antiguas.

### Dónde se instalan las skills {#where-the-skills-go}

| `--target` | Carpeta | Se usa sin `--target` |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | Siempre |
| `claude` | `~/.claude/skills`, o `skills` en `CLAUDE_CONFIG_DIR` | Si `~/.claude` existe |
| `codex` | `~/.codex/skills` | Si la carpeta existe |
| `antigravity` | `~/.gemini/config/skills` | Si la carpeta existe |
| `hermes` | `~/.hermes/skills`, o `skills` en `HERMES_HOME` | Si la carpeta existe |
| `dir:<path>` | Una carpeta que usted elige, en su propio equipo | Nunca |

Con `--scope project`, las carpetas están en el repositorio, por ejemplo `.agents/skills` y `.claude/skills`. Inclúyalas en un commit para compartir las skills con su equipo de trabajo.

### Instalar sin LeapMux {#install-without-leapmux}

`npx skills add leapmux/leapmux` instala las skills desde el repositorio de GitHub. Allí está la versión más reciente, que puede describir funciones que su LeapMux no tiene.

## Modificar una skill {#change-a-skill}

Puede editar los archivos instalados. LeapMux no sustituye un archivo que usted modificó, por lo que tampoco lo actualiza.

- Para comparar su copia con el original, ejecute `leapmux skill diff leapmux-review`. En la aplicación, abra la fila de la máquina en **Developer Tools** y seleccione **View Diff**.
- Para volver al original, seleccione **Reset to Bundled** en la aplicación o ejecute `leapmux skill install leapmux-review --force`. La aplicación guarda antes una copia de seguridad del archivo que usted modificó.
- Para eliminar una skill, ejecute `leapmux skill uninstall leapmux-review`. Añada `--dry-run` para ver antes qué elimina el comando.

## Leer una skill {#read-a-skill}

`leapmux skill show leapmux-review` muestra una skill en un shell. `leapmux guide` muestra la skill `leapmux` o una de sus secciones. También puede leer todas las skills aquí:

| Skill | Más páginas de la skill |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [Elegir agentes](/skills/leapmux/references/choose-agents.md), [estado de la pestaña](/skills/leapmux/references/tab-status.md), [supervisar agentes](/skills/leapmux/references/supervise-agents.md), [worktrees](/skills/leapmux/references/worktree-coordination.md), [comprobaciones del trabajo combinado](/skills/leapmux/references/integration-verification.md), [comandos remotos](/skills/leapmux/references/remote-execution.md), [comandos del navegador](/skills/leapmux/references/browser.md), [memoria compartida](/skills/leapmux/references/memory.md), [detalles de los comandos](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [Formatos y límites](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [Comandos de comprobación y archivos completos](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [Esquemas para una revisión](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [Examen cruzado](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## Dar esta documentación a un agente {#give-an-agent-these-docs}

Un agente sin las skills puede leer la documentación en formato Markdown. [llms.txt](/llms.txt) enumera todas las páginas y todas las skills.

## Páginas relacionadas {#related}

- [Usar la línea de comandos](/docs/cli/cli-guide/): el comando que usan las skills.
- [Comandos dentro de una pestaña](/docs/cli/inside-a-tab/): qué puede y qué no puede hacer un agente en una pestaña.
- [Comandos para las skills](/docs/reference/commands/devtools/): todas las opciones de `leapmux skill`.
