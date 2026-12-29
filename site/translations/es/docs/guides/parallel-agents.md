---
title: "Ejecutar agentes en paralelo"
description: "Reparta una tarea entre dos agentes, cada uno en su worktree de Git, responda a sus preguntas, revise y fusione ambos resultados y, al final, haga limpieza."
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

En esta guía, una tarea se reparte entre dos agentes que trabajan al mismo tiempo. Cada agente recibe su propio worktree de Git, que es una carpeta independiente con su propia rama, de modo que ninguno sobrescribe los archivos del otro.

El ejemplo añade un límite de frecuencia al inicio de sesión de un servicio web. Claude Code escribe el código, y Codex escribe la documentación.

## Antes de empezar {#before-you-begin}

- Un repositorio de Git con al menos un commit, en la máquina que ejecuta sus agentes.
- Dos agentes que funcionen en LeapMux. También puede iniciar dos veces el mismo agente.
- Dos tareas que modifiquen archivos distintos. Si los agentes modifican las mismas líneas, se produce un conflicto al fusionar.

## En la aplicación {#in-the-app}

1. Haga clic en **New Agent** en la barra de pestañas, o presione `⌘N` / `Ctrl+N`, y seleccione la carpeta de su repositorio.
2. Haga clic en el botón que muestra la rama, como `main · Use Current State`, y seleccione **Create New Worktree**.
3. Escriba `rate-limit` en **Branch name** y compruebe que **Base branch** sea `main`.
4. Seleccione Claude Code debajo del campo de mensaje y seleccione **Keep Draft**.
5. Escriba la primera tarea y haga clic en **Send**:

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   El agente se inicia en segundo plano, y el lanzador permanece abierto.
6. Escriba `rate-limit-docs` en **Branch name**, seleccione Codex, escriba la segunda tarea y haga clic en **Send**:

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

La barra lateral izquierda muestra ahora una fila para cada rama, con la pestaña de su agente. Mientras tanto, puede trabajar en otra cosa. Presione `⇧⌘A` / `Ctrl+Shift+A` para ir a la siguiente pestaña que requiere su atención, y responda a su pregunta o a su solicitud de aprobación.

Cuando ambos agentes hayan terminado, complete el trabajo:

1. Revise cada rama. La página [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/) muestra cómo hacerlo.
2. Pida a cada agente que confirme sus cambios.
3. Abra una pestaña de terminal en el checkout principal y fusione las ramas. Sustituya `npm test` por la comprobación de su proyecto:

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. Cierre la pestaña de cada agente y seleccione **Delete Worktree** en el cuadro de diálogo. Esta acción también elimina la rama, que ya no necesita después de la fusión.

## Con un solo coordinador {#with-one-coordinator}

Un solo agente puede realizar estos pasos por usted. [Instale las Agent Skills](/docs/cli/agent-skills/), inicie un agente en el repositorio y envíe este mensaje:

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

Los agentes nuevos se abren como pestañas hijas debajo del coordinador. El coordinador responde a las preguntas rutinarias de esos agentes, revisa los cambios que hacen y le pregunta a usted antes de hacer algo arriesgado. Si definió un [rol](/docs/workspace/shared-memory/#give-an-agent-a-role) con varios agentes, también puede pedir a un consejo de agentes que compare enfoques con ese rol:

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="Un agente divide su tile en una cuadrícula e inicia tres agentes como sus pestañas hijas, cada uno en su propio worktree de Git. Las pestañas hijas aparecen debajo de él en la barra lateral. Cada uno de esos agentes edita un archivo, y el primer agente informa de los resultados." caption="Un agente inicia otros tres, espera a que terminen e informa de los resultados." >}}

## Desde la línea de comandos {#from-the-command-line}

Abra una pestaña de terminal de LeapMux en el checkout principal, en la rama `main`. Así, los comandos usan esta máquina y este repositorio.

Inicie ambos agentes y guarde sus ID:

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

Cada agente se inicia con sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) (permisos **Smart** de forma predeterminada), lo que reduce el número de preguntas. La página [Permisos y aprobaciones](/docs/agents/permissions/) lo explica.

Espere hasta que cada agente termine o necesite una respuesta:

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

Si el segundo comando muestra una solicitud, respóndala en la pestaña del agente o con `leapmux agent approve "$A"`. Después, ejecute de nuevo ambos comandos.

Lea ambos cambios, fusiónelos y ejecute su comprobación:

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

Cierre las pestañas y elimine los worktrees con sus ramas. `worktree remove` se niega a eliminar commits que no existen en ningún otro lugar, como los de una rama que usted no ha fusionado ni enviado al repositorio remoto:

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## Siguientes pasos {#next-steps}

- [Verificar el trabajo en paralelo antes de fusionarlo](/docs/guides/verify-parallel-work/): pruebe el resultado combinado antes de modificar `main`.
- [Obtener una segunda opinión](/docs/guides/second-opinion-review/): pida a otro agente que revise el resultado.
- [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/): conserve el trabajo o elimínelo, y encuentre worktrees antiguos.
