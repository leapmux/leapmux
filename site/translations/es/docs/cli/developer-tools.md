---
title: "Configurar las herramientas de desarrollo"
description: "Instale el comando leapmux, su autocompletado y las Agent Skills en cada máquina, en la aplicación o con leapmux setup, y repárelos o elimínelos."
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

Las herramientas de desarrollo son el comando `leapmux` para su propia terminal y las Agent Skills para sus agentes. Esta página muestra cómo instalarlas, repararlas y eliminarlas. LeapMux las instala para la cuenta que usted tiene en una máquina:

| Interruptor | Instala | Dónde |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx` y el autocompletado para Bash, Zsh, Fish, PowerShell, Nushell y Elvish | `~/.local/bin`. En Windows: `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | Las [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills` y las carpetas de los agentes que LeapMux encuentra, como `~/.claude/skills` |

En macOS y Linux, LeapMux instala ambos comandos como enlaces simbólicos. `lmx` apunta a `leapmux` en la misma carpeta. LeapMux Desktop y un Worker comparten los dos enlaces si se ejecutan con la misma cuenta del sistema operativo. Si ambos usan la misma compilación, cualquiera de los dos puede iniciarse sin cambiar la copia de `leapmux` que ejecuta su shell.

## Instalarlas en la aplicación {#install-them-in-the-app}

LeapMux comprueba cada máquina cuando se conecta. De forma predeterminada, aparece un aviso si alguno de los dos interruptores está desactivado o si las herramientas necesitan una reparación. Esto incluye los casos en que faltan archivos o están desactualizados. LeapMux omite las máquinas sin conexión y aquellas con las que no puede comunicarse.

Haga clic en **Review…** para ver la máquina afectada en **Preferences → Developer Tools**. Cuando LeapMux Desktop muestra el botón **Set Up**, puede activar las herramientas que faltan en este equipo en un solo paso. Puede [desactivar los recordatorios de instalación](/docs/preferences/settings/#developer-tools) sin modificar las herramientas.

1. Abra **Preferences → Developer Tools**. La lista muestra sus Workers, que son las máquinas que ejecutan agentes por usted. LeapMux Desktop también muestra el equipo que está usando.
2. Active **Terminal**, **Coding agents** o ambos para una máquina. Si tiene varias máquinas, **Turn On Terminal for All** y **Turn On Coding Agents for All** lo hacen para todas ellas.
3. Abra una ventana de terminal nueva en esa máquina y ejecute `leapmux --version`.

{{< screenshot src="preferences-devtools" alt="La página Developer Tools con una fila para una máquina Linux y otra para una máquina Windows. Cada fila tiene los interruptores Terminal y Coding agents, y la fila de Windows muestra 1 issue y el botón Fix (1)." caption="Hay una fila para cada máquina. El botón Fix aparece cuando un interruptor está activado y algo necesita una reparación." >}}

- **Reparar:** **Fix** repara un interruptor, y **Fix All** lo repara todo. Un número en el botón indica cuántos archivos sustituye LeapMux. Antes guarda una copia de cada uno, y **Changes** enumera las copias.
- **Actualizar:** LeapMux Desktop y cada Worker actualizan sus propias herramientas al iniciarse. Si **Coding agents** está activado, actualizan las skills que gestiona LeapMux y conservan las copias que usted modificó. Si más adelante instala otro agente, haga clic en **Fix** para añadir las skills a la carpeta de ese agente.
- **Eliminar:** Desactive un interruptor. LeapMux elimina los archivos que instaló y conserva los que usted modificó.
- **Inicio del shell:** LeapMux añade una línea al archivo de inicio de su shell. Para verla, abra la fila de una máquina y seleccione **Show Startup Line**. Si elimina la línea, LeapMux vuelve a añadirla solo cuando usted selecciona **Add It Back**. En el caso de Fish, LeapMux añade archivos en su lugar.

## Instalarlas desde un shell {#install-them-from-a-shell}

`leapmux setup` hace lo mismo en el equipo donde lo ejecuta. Muestra su plan y le pregunta antes de cambiar algo:

```sh
leapmux setup
```

- Añada `terminal` o `agents` para configurar solo una de las dos partes, y `--off` para eliminarlas.
- `--dry-run` solo muestra el plan, y `--yes` omite la pregunta.
- `--force` también sustituye los archivos que usted modificó. Antes guarda copias.
- `leapmux setup status` muestra qué está activado y qué necesita una reparación.

Para configurar otros Workers, use los interruptores de la aplicación. `leapmux setup --worker name:build-box` lo hace desde un shell, pero necesita un inicio de sesión aparte con `--scope "worker:setup"`. Ese inicio de sesión sustituye al habitual, por lo que después debe volver a iniciar sesión sin `--scope`.

La [Referencia de comandos](/docs/reference/commands/devtools/) enumera todas las opciones. Para cargar el autocompletado por su cuenta, use el script que muestra `leapmux completion <shell>`.

## Si algo sale mal {#if-something-goes-wrong}

- **En Windows, el interruptor Terminal informa de otro programa `leapmux`:** LeapMux no sustituye un programa que no instaló. Mueva ese programa a otro lugar y vuelva a activar el interruptor.
- **Su shell no encuentra `leapmux`:** Abra una ventana de terminal nueva. Si sigue sin encontrarlo, ejecute `leapmux setup status` en una pestaña de terminal de LeapMux.

## Páginas relacionadas {#related}

- [Usar la línea de comandos](/docs/cli/cli-guide/): inicie sesión y ejecute sus primeros comandos.
- [Agent Skills](/docs/cli/agent-skills/): qué pueden hacer sus agentes con las skills.
