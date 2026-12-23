---
title: "Verificar el trabajo en paralelo antes de fusionarlo"
description: "Pruebe los cambios combinados de varias ramas en una copia temporal, en esta o en otra máquina. Sus ramas y sus worktrees permanecen intactos."
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

Dos ramas pueden superar sus pruebas por separado y, aun así, fallar juntas. Por ejemplo, un agente cambia el nombre de una función, y el otro agente añade una llamada nueva al nombre anterior. Git fusiona ambos cambios sin conflictos, y las pruebas fallan en `main`.

Esta guía muestra cómo probar antes el resultado combinado. LeapMux fusiona las ramas en una copia independiente y ejecuta allí sus pruebas. No modifica sus ramas, sus worktrees ni `main`.

Los ejemplos usan las ramas `rate-limit` y `rate-limit-docs` de la guía [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/).

## Antes de empezar {#before-you-begin}

- Dos o más worktrees de un mismo repositorio. Cada rama contiene su trabajo en commits.
- Un comando que pruebe su proyecto a partir de una copia nueva. Los ejemplos usan `npm ci && npm test`.
- Un repositorio sin submódulos. Esta comprobación no los admite.

## Pedir la comprobación a un agente {#ask-an-agent}

La aplicación no tiene ningún botón para esta comprobación. La forma más rápida es pedírselo a un agente que trabaje en el repositorio. Cambie los nombres y el comando:

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

Si usa [`/leapmux-delegate`](/docs/cli/agent-skills/), su agente realiza esta comprobación por sí mismo antes de que usted fusione las ramas.

## Hacer la comprobación por su cuenta {#check-it-yourself}

Abra una pestaña de terminal de LeapMux en el checkout principal. Así, los comandos usan esta máquina y este repositorio.

1. Busque archivos que ambas ramas hayan modificado y conflictos de fusión:

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   El comando muestra los archivos que ambas ramas modificaron. La línea con ambos worktrees empieza por `clean` o por `conflict`. Si hay un conflicto, pida a uno de los agentes que fusione la otra rama en la suya. Después, vuelva a empezar.

2. Combine las ramas y guarde el resultado como una instantánea. Una instantánea contiene los archivos fusionados, pero no las ramas ni el historial. El orden de las ramas es el orden de la fusión:

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   Si un worktree tiene cambios sin confirmar, el comando se detiene. Pida al agente que los confirme. También puede añadir `--committed` para omitirlos, o `--working` para incluirlos. `--working` incluye un archivo nuevo solo si usted añade `--include-untracked <path>`.

3. Ejecute sus pruebas en la instantánea:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux escribe los archivos en una carpeta temporal, ejecuta allí el comando y elimina la carpeta. El comando muestra `passed` y termina con el código 0, o muestra `failed` con el final de la salida de las pruebas y termina con el código 1. Con `--require-current`, termina con el código 5 si una rama ha cambiado desde el paso 2.

La carpeta temporal contiene solo los archivos de los que Git hace seguimiento. No tiene `node_modules` ni `.env`, por lo que su comando debe crear lo que necesita. No es un sandbox (entorno aislado): el comando se ejecuta con los mismos permisos que usted.

Cuando se superen las pruebas, fusione las ramas como de costumbre y ejecute de nuevo las pruebas en `main`. Esto es importante cuando `main` ha recibido commits nuevos mientras tanto o cuando una prueba lee el historial de Git.

## Hacer la comprobación en otra máquina {#check-it-on-another-machine}

Use esta opción para hacer pruebas en Linux cuando trabaja en un Mac, o cuando su equipo es demasiado lento. La otra máquina debe ser uno de sus [Workers](/docs/machines/workers/). No necesita ninguna copia del repositorio.

1. Vea qué enviaría LeapMux y compruebe que la máquina está lista. Este paso todavía no envía nada:

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   El primer comando muestra todos los archivos. Busque secretos que alguien haya incluido por error en un commit.

2. Envíe la instantánea y ejecute allí las pruebas:

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

Repita `--on` para usar varias máquinas al mismo tiempo. Las pruebas empiezan cuando todas las máquinas están listas.

`Ctrl+C` finaliza solo la salida, y las pruebas continúan. Al principio, el comando muestra el ID de la ejecución. Úselo para ver el resultado más adelante o para detener las pruebas:

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## Si algo sale mal {#if-something-goes-wrong}

- **El resultado contiene `cleanup unconfirmed`:** LeapMux no pudo comprobar que el programa hubiera terminado ni que la carpeta temporal ya no existiera. Revise esa máquina antes de volver a ejecutar el comando.
- **La conexión se interrumpe mientras inicia una ejecución:** Use `leapmux worktree status <run>`. Si muestra `unknown`, LeapMux no puede saber si las pruebas empezaron. Cancele la ejecución e inicie una nueva.
- **El inicio tarda demasiado:** Cada máquina debe estar lista en un plazo de 15 minutos, incluida la transferencia. Una transferencia de 1 GiB por una conexión con una latencia de 30 ms ya supera ese plazo. El tamaño máximo es de 2 GiB.
- **La instantánea ya no existe:** LeapMux elimina una instantánea después de 24 horas. Cree una nueva.
- **Faltan archivos de Git LFS:** La carpeta temporal contiene solo los pequeños archivos de puntero.

## Siguientes pasos {#next-steps}

- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): lea el cambio de cada agente antes de fusionarlo.
- [Ejecutar agentes desde CI](/docs/guides/run-in-ci/): pruebe cada envío al repositorio remoto sin ejecutar ningún comando.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify): todas las opciones y la salida para scripts.
