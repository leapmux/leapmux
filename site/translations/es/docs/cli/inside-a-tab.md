---
title: "Comandos dentro de una pestaña"
description: "Qué ofrece una pestaña de LeapMux a un agente o script (el comando leapmux, un inicio de sesión y una carpeta para archivos temporales) y qué no puede hacer."
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

Un agente o un script que se ejecuta en una pestaña de LeapMux puede usar el comando `leapmux` sin ninguna configuración. Esta página explica qué ofrece una pestaña a un comando, qué le deniega y cómo un script le informa a usted de su trabajo.

## Qué ofrece una pestaña a un comando {#what-a-tab-gives-to-a-command}

- **El comando:** `leapmux` y `lmx` están en el `PATH`, en la versión que corresponde a la máquina. Solo el `.AppImage` de LeapMux Desktop no los contiene.
- **Un inicio de sesión:** El Worker tiene una sola credencial de la cuenta de usted para todas las pestañas de ese Worker. Da acceso a todos los espacios de trabajo y a todas las máquinas de esa cuenta, y no solo a esta pestaña. Deja de ser válida cuando se cierra el último agente o la última terminal del Worker.
- **Valores predeterminados:** `self` es la propia pestaña. Un agente o una terminal nuevos se abren junto a ella, en la misma máquina y en la misma carpeta.
- **Una carpeta para archivos temporales:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) contiene su ruta.

Para ver en nombre de qué pestaña actúa un comando, ejecute:

```sh
leapmux whoami
```

LeapMux pasa esta información en variables de entorno, como `LEAPMUX_CONTROL_TAB_ID`. La [Referencia de la CLI](/docs/reference/cli-reference/#variables-in-a-tab) las enumera. No las defina usted mismo.

Una [terminal Quake](/docs/workspace/terminals/#quake-terminal) pertenece a una carpeta y no a una pestaña. En ella, `self` significa la terminal o la máquina. Un comando para una pestaña o para un agente necesita un destino.

## Qué no puede hacer una pestaña {#what-a-tab-cannot-do}

La credencial de las pestañas permite menos que el inicio de sesión de usted:

- **Administración:** `leapmux admin` no se ejecuta en una pestaña.
- **Espacios de trabajo:** Una pestaña no puede crear, renombrar, archivar ni eliminar un espacio de trabajo normal. Crear, editar o eliminar una [automatización](/docs/automations/) crea, renombra o elimina su propio espacio de trabajo a través del Worker.
- **Su cuenta:** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key` y `leapmux worker email-instructions` no usan la credencial de las pestañas. Funcionan donde LeapMux se ejecuta en modo Solo. En otra máquina, necesitan que ejecute en ella `leapmux auth login`. Después, los agentes de esa máquina también pueden usar este inicio de sesión.
- **Otro Hub:** `leapmux browser` y cada comando que publica un artefacto rechazan `--hub`, porque actúan en nombre de esta pestaña. Estos comandos son `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, `leapmux artifact group revise` con archivos o un manifiesto y `leapmux artifact group create`. Otros comandos con `--hub` usan el inicio de sesión de usted.
- **Máquinas SSH:** Solo funcionan `leapmux ssh list` y `leapmux ssh get`. Un comando con `--ssh` puede usar las máquinas que ya están conectadas.
- **Sus propios permisos:** Un agente no puede responder a sus propias preguntas ni a sus propias solicitudes de aprobación. Puede cambiar su propio modelo y su propio nivel de esfuerzo, pero no sus permisos. No puede enviarse a sí mismo un comando de barra (slash command), excepto `/clear` y `/compact`. Tampoco pueden hacer nada de esto por él las terminales, los agentes ni las automatizaciones que ese agente haya abierto o modificado. En cambio, un agente sí puede hacer todo esto por otro agente que no sea el que lo abrió.
- **Las reglas de la memoria compartida:** Un agente puede leer la [memoria compartida](/docs/workspace/shared-memory/) y modificar entradas, roles, instrucciones, ajustes de la memoria y valores predeterminados de inicio. Los cambios de alto impacto en entradas y cualquier cambio en roles, instrucciones, ajustes de la memoria o valores predeterminados de inicio se aplican de inmediato y añaden una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/), incluso mientras la memoria compartida está desactivada. Un agente no puede descartar ni posponer una tarjeta de revisión, responder a preguntas sobre cambios de repositorio remoto o coincidencias con archivos, vincular repositorios ni importar notas.
- **La propia pestaña:** Una pestaña puede cerrarse o reiniciarse a sí misma solo con `--allow-self`.

La página [Modelo de confianza](/docs/security/trust-model/) explica a qué da acceso esta credencial.

## Guardar los archivos temporales en LEAPMUX_DIR {#keep-scratch-files-in-leapmux_dir}

En cada agente y en cada terminal, la variable `LEAPMUX_DIR` contiene la ruta de la carpeta `.leapmux` situada en la raíz del repositorio. Fuera de un repositorio, la carpeta está en la carpeta de trabajo. Cada worktree tiene la suya.

Escriba un archivo en su carpeta `tmp` y pase la ruta a un comando:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **Escriba `${LEAPMUX_DIR:?}` con `:?`:** Así, el comando se detiene cuando la variable está vacía. Sin esta comprobación, `"$LEAPMUX_DIR/tmp"` se convierte en `/tmp`, que comparten todos los programas de la máquina.
- **Indique a otro agente la ruta completa, no la variable:** Un agente en otro worktree tiene otro `LEAPMUX_DIR`. El argumento de `--file` es seguro, porque es su propio shell el que lee el archivo.
- **Fuera de LeapMux:** Defina la variable usted mismo en la carpeta del repositorio:

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

El propio LeapMux usa estas carpetas:

| Carpeta | Contiene | Git la ignora |
| --- | --- | --- |
| `plans` | Una copia de cada plan de un agente | Sí |
| `uploads` | Archivos adjuntos que LeapMux guarda para un agente | Sí |
| `ledgers` | Notas que los agentes toman durante una tarea larga | Sí |
| `tmp` | Archivos temporales | Sí |
| `conf` | Ajustes del equipo de trabajo confirmados en Git, como `roles.yaml` para [roles de repositorio](/docs/workspace/shared-memory/#share-roles-in-a-repository) | No |

LeapMux añade las cuatro primeras a `.git/info/exclude`, una lista de archivos ignorados que existe solo en su copia del repositorio. Su `.gitignore` no cambia.

## Abrir pestañas hijas {#open-child-tabs}

Una pestaña hija aparece debajo de su pestaña padre en la barra lateral y se cierra con ella. Un agente que inicia agentes auxiliares usa esta función para que usted vea qué pestañas van juntas:

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- Sin `--child`, una pestaña nueva no tiene pestaña padre. Esto también se aplica a una pestaña que abre un agente.
- `--parent <tab>` selecciona otra pestaña padre. También funciona en un shell fuera de LeapMux. Solo un agente o una terminal puede ser la pestaña padre.
- Una pestaña que abre con `--child` o `--parent` se inicia con `--attention delegated`, lo que mantiene sus alertas fuera de las notificaciones del usuario mientras la pestaña padre la supervisa. Pase `--attention normal` para notificar directamente al usuario, o `--attention muted` para silenciar todas las notificaciones de la pestaña.
- `leapmux tab set-parent <tab> <parent>` coloca una pestaña abierta debajo de otra, y `leapmux tab set-parent <tab> --top-level` la devuelve al nivel superior y, si está delegada, la cambia a `normal`. Ambas pestañas deben estar en el mismo espacio de trabajo.
- `leapmux tab set-attention <tab> <normal|delegated|muted>` cambia el modo de notificación de una pestaña abierta.

Una pestaña hija puede usar otra carpeta, otro worktree u otra máquina.

## Informar al usuario de lo que ocurre {#tell-the-user-what-happens}

Asigne a cada script una clave distinta con `--key`. La pestaña muestra la entrada más reciente. Si vuelve a usar la misma clave para definir un estado, sustituye la entrada completa. Si al borrar esa clave quedan otras entradas, la pestaña muestra la más reciente de ellas.

En este ejemplo, el script informa del progreso, muestra un fallo y borra su propia entrada.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

Los tonos son `neutral`, `success`, `warning` y `error`. Si omite `--progress`, el comando elimina el porcentaje de la entrada. La entrada se conserva hasta que usted la sustituya o la borre, se cierre la pestaña o se detenga el Worker de esa pestaña.

Para [mostrar hitos en sus propias skills](/docs/cli/agent-skills/#show-milestones-in-your-own-skills), proporcione al agente la guía integrada con `leapmux guide tab-status`.

Envíe una notificación a cada ventana abierta de LeapMux. Cuando la ventana está oculta, usted también recibe una notificación de escritorio si activó **Desktop notifications**:

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

Cuando LeapMux identifica la pestaña de agente o de terminal que envió la notificación, haga clic en el botón de la notificación para abrir esa pestaña. Use `--tab <tab>` o `--workspace <workspace>` para abrir otro destino.

Ponga una pestaña en primer plano en cada ventana abierta con `leapmux tab reveal <tab>`.

Para entregar al usuario un informe o un archivo, publique un [artefacto](/docs/workspace/artifacts/).

## Si algo sale mal {#if-something-goes-wrong}

- **El shell no encuentra `leapmux`:** La máquina ejecuta el `.AppImage`, o el perfil de su shell sustituyó el `PATH`. En el segundo caso, ejecute `"$LEAPMUX_CONTROL_CLI"`, que contiene la ruta completa del comando.
- **Se ejecuta antes otro `leapmux`:** Esto no es un problema. Cuando su perfil coloca otra versión en primer lugar en el `PATH`, ese programa pasa el comando a la versión de la pestaña. Defina `LEAPMUX_NO_CONTROL_HANDOFF=1` para impedirlo.
- **“no Hub selected”:** El comando necesita [que usted inicie sesión](#what-a-tab-cannot-do).
- **“not allowed for delegation tokens”:** La credencial de las pestañas no permite este comando. Ejecútelo en un shell fuera de LeapMux o en la aplicación.

## Páginas relacionadas {#related}

- [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/): haga que un script o un agente espere a otros agentes.
- [Dejar que un agente use el navegador](/docs/cli/agent-browser/): abra y compruebe una página desde una pestaña.
- [Abrir una pestaña](/docs/workspace/open-a-tab/#open-a-child-tab): pestañas padre e hijas en la aplicación.
