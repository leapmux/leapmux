---
title: "Automatizar tareas periódicas con roles"
description: "Combine roles de repositorio, valores predeterminados de inicio, memoria compartida y automatizaciones: corrija CI, envíe resúmenes y clasifique pull requests."
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

Esta guía combina [roles de repositorio](/docs/workspace/shared-memory/#share-roles-in-a-repository), [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults), [memoria compartida](/docs/workspace/shared-memory/) y [automatizaciones](/docs/automations/) en una sola configuración periódica para un repositorio de Git. Al terminar, su máquina supervisa CI en `main`, envía un resumen cada mañana de lunes a viernes y clasifica por sí sola los pull requests de Dependabot.

## Antes de empezar {#before-you-begin}

Necesita lo siguiente:

- Una máquina (Worker) en línea con al menos un agente de programación instalado y con la sesión iniciada.
- Un checkout de Git en esa máquina, como `~/src/payments-api`, y la CLI de GitHub (`gh`) con la sesión iniciada.
- La [memoria compartida](/docs/workspace/shared-memory/#turn-the-shared-memory-on) activada en **Preferences → Memory**, para que las ejecuciones compartan datos e instrucciones del repositorio.
- Los [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) configurados en **Preferences → Agents** para **New automations** (valor predeterminado: permisos **Smart**). Los roles sobrescriben solo los campos que definen, de modo que los valores predeterminados de inicio aportan el resto.

## 1. Definir roles reutilizables en `.leapmux/conf/roles.yaml` {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

Cree `.leapmux/conf/roles.yaml` en la raíz de su repositorio para que cada automatización y cada miembro de su equipo de trabajo compartan los mismos roles. Cada rol indica `when` (para que los agentes y las skills sepan cuándo elegirlo), `instructions` y una lista ordenada de respaldo en `agents`. LeapMux inicia el primer agente de la lista que esté instalado y permitido en esa máquina.

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

Compruebe que LeapMux lee el archivo sin errores:

```sh
leapmux role list --dir ~/src/payments-api
```

Verá `CI Fixer`, `Reviewer` y `Morning Digest` con origen `repository`.

## 2. Escribir tres archivos de automatización {#2-write-three-automation-files}

Guarde cada automatización en un archivo YAML. Sustituya `~/src/payments-api` por la ruta de su checkout en el Worker y cambie `zone` por su zona horaria IANA.

En un archivo de automatización, `agent.worktree` define **Branch prefix** para **Create New Worktree**. LeapMux añade la fecha y la hora al nombre de la rama de cada ejecución, por lo que `worktree: automation/ci` crea ramas que comienzan por `automation/ci-`.

### Corregir fallos de CI en `main` {#fix-broken-ci-on-main}

Esta automatización consulta CI en `main` cada 10 minutos. La comprobación termina con el código `126` si `gh` falla (para que una caída de la red nunca inicie un agente), termina con el código `0` cuando CI pasa o cuando ya hay un pull request `automation/ci-*` pendiente de revisión, y termina con el código `1` cuando CI falla. Con `notify_when_done: false`, las ejecuciones silenciosas no aparecen en la barra lateral salvo que el agente llame a `leapmux notify`.

Guarde el archivo como `ci-fixer.yaml`:

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
      run=$(gh run list --branch main --workflow CI --event push --limit 1 \
        --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
      open=$(gh pr list --state open --limit 100 --json headRefName,url \
        --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
      case $run in
        failure*|timed_out*|startup_failure*) ;;
        *) exit 0 ;;
      esac
      [ -z "$open" ] || exit 0
      echo "CI failed on main: ${run#* }"
      exit 1
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### Resumen matutino del repositorio de lunes a viernes {#weekday-morning-repository-digest}

Esta automatización se ejecuta de lunes a viernes a las `09:00` con un retraso aleatorio de hasta 15 minutos (`random_delay: 15m`). Con `notify_when_done: true`, la ejecución terminada aparece en [Pestañas que requieren su atención](/docs/workspace/attention/) cuando el resumen está listo.

Guarde el archivo como `morning-digest.yaml`:

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### Clasificar pull requests de Dependabot con `only_if` {#triage-dependabot-pull-requests-with-only_if}

Esta automatización se ejecuta todos los días a las `09:00` solo cuando hay al menos un pull request de Dependabot abierto. En `only_if`, el código de salida `0` inicia la ejecución, `1` la omite y `2` informa de un error si `gh` falla.

Guarde el archivo como `dependabot-triage.yaml`:

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. Probar, crear y ejecutar las automatizaciones {#3-test-create-and-run-the-automations}

Pruebe cada archivo antes de crear la automatización. `leapmux automation test --file <path>` valida el YAML, comprueba que el rol se resuelva correctamente y ejecuta cada comando `check` y `only_if` sin iniciar ningún agente:

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

Confirme que cada comando muestra el código de salida y la salida esperados. A continuación, cree las automatizaciones en su Worker:

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

Inicie una ejecución manual para comprobar el flujo completo sin esperar a la programación horaria:

```sh
leapmux automation run "Morning repository digest"
```

Cada automatización aparece como un espacio de trabajo propio en la barra lateral izquierda, y la ejecución manual abre una pestaña dentro de **Morning repository digest**.

## 4. Inspeccionar las ejecuciones y revisar los cambios de los agentes {#4-inspect-runs-and-review-agent-changes}

- **Inspeccionar las ejecuciones:** Abra el menú **`⋯`** del espacio de trabajo de una automatización en la barra lateral izquierda y seleccione **Show Runs…** (o ejecute `leapmux automation runs "Fix CI on main"`) para ver el estado, la duración y los worktrees conservados de cada ejecución, o para usar **Pause** o **Run Now**.
- **Revisar los cambios de los agentes en las automatizaciones:** Si un agente crea, edita o elimina una automatización, [Pestañas que requieren su atención](/docs/workspace/attention/) muestra **New Automation**, **Changed Automation** o **Deleted Automation**. Haga clic en **Review…** para inspeccionar cada campo modificado o en **Restore** para restaurar una versión anterior.
- **Revisar los cambios de los agentes en roles y valores predeterminados de inicio:** Cuando un agente crea, edita o elimina un rol de cuenta, edita instrucciones, activa o desactiva la memoria compartida o cambia los valores predeterminados de inicio, el cambio se aplica de inmediato y añade una tarjeta en **Tabs That Need You**. Haga clic en **Review…** para inspeccionar los cambios acumulados y las versiones anteriores, haga clic en **Restore** para revertir el cambio (lo que incluye restaurar las entradas eliminadas junto con un rol) o haga clic en **Acknowledge** para mantener el estado actual.
- **Dejar que un agente escriba automatizaciones nuevas:** Instale [Agent Skills](/docs/cli/agent-skills/) en **Preferences → Developer Tools**; después, invoque `/leapmux-automations` en cualquier pestaña de agente y describa la programación horaria o la comprobación que desea. El agente escribe el YAML, prueba cada comprobación con `leapmux automation test --file <path>` y crea la automatización por usted.

## Siguientes pasos {#next-steps}

- [Crear una automatización](/docs/automations/create-an-automation/): todas las opciones del formulario **New Automation**.
- [Comprobaciones y condiciones](/docs/automations/checks/): códigos de salida, reglas de shell y más ejemplos probados.
- [Ejecuciones, limpieza y cambios hechos por agentes](/docs/automations/runs/): retención, limpieza de worktrees y confianza en carpetas.
- [Memoria compartida y roles](/docs/workspace/shared-memory/): roles de cuenta, ámbitos de la memoria y **Tidy Up Regularly…**.
