---
title: "Comprobaciones y condiciones"
description: "Escriba comprobaciones y condiciones Only if para automatizaciones: códigos de salida, shells, formato YAML, límites de salida y ejemplos probados."
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

Una **comprobación** consulta un sistema periódicamente e inicia una ejecución cuando detecta un problema. Una condición **Only if** se ejecuta antes de cada ejecución programada o activada por una comprobación y decide si la ejecución puede iniciarse. Esta página explica los códigos de salida, los shells, los límites y comandos probados.

## Códigos de salida frente a frente {#exit-codes-side-by-side}

Las comprobaciones y las condiciones **Only if** dan significados opuestos al código de salida `0`:

| Código de salida | En una comprobación (`check`) | En una condición (`only_if`) |
| --- | --- | --- |
| `0` | Nada que hacer. No se inicia ninguna ejecución. | La condición se cumple. La ejecución se inicia. |
| `1` | Problema detectado. Se inicia una ejecución. | La condición no se cumple. No se inicia ninguna ejecución. |
| `2` a `125` | Problema detectado. Se inicia una ejecución. | Error. No se inicia ninguna ejecución y LeapMux le avisa sin pausar la automatización. |
| `126` o superior | Error. Tres errores seguidos le avisan mientras la comprobación mantiene su intervalo. | Error. No se inicia ninguna ejecución y LeapMux le avisa sin pausar la automatización. |

En una comprobación, termine con el código `126` en lugar de `1` ante un fallo de transporte o falta de inicio de sesión. En ese caso, LeapMux omite la ejecución en lugar de iniciar un agente en cada intervalo y muestra una alerta en **Tabs That Need You** tras tres errores seguidos. En una condición **Only if**, termine con el código `2` ante un error para que LeapMux muestre una alerta de inmediato sin pausar la automatización, en lugar de confundir el error con “nada que hacer”.

Mientras una ejecución iniciada por una comprobación está trabajando, LeapMux retiene esa comprobación en lugar de ejecutarla según su intervalo y después espera 30 minutos tras terminar la ejecución antes de volver a comprobar. Consulte [Ejecuciones superpuestas](/docs/automations/runs/#overlapping-runs) para ver cómo interactúan las comprobaciones con otros eventos y con las carpetas compartidas.

## Cómo ejecuta LeapMux los comandos {#how-leapmux-runs-commands}

LeapMux ejecuta cada comprobación y cada condición directamente en el Worker, con su cuenta del sistema operativo y sin solicitar aprobación.

- **Entorno del shell:** LeapMux carga el entorno de su shell de inicio de sesión (incluidos `PATH` y las variables exportadas) y después ejecuta el comando en un shell limpio sin cargar perfiles interactivos. Los alias y las funciones de `~/.bashrc` o `~/.zshrc` no existen en una comprobación, así que use el nombre de un programa en `PATH` o su ruta completa.
- **Programas ausentes:** `sh`, `bash`, `zsh`, `fish` y PowerShell terminan con el código `127` cuando falta un programa, lo que LeapMux trata como un error. `tcsh`, `csh`, `nu`, `xonsh` y `elvish` ocultan un programa ausente detrás del código de salida `1` o `2`, lo que parece un problema en una comprobación. En **Only if**, `tcsh`, `csh`, `nu` y `xonsh` también ocultan un programa ausente o un error detrás del código de salida `1`, lo que parece “sin ejecución”. Pruebe antes el comando con **Test Check**, **Test Condition** o `leapmux automation test`.
- **Pipes:** En una tubería (`a | b`), solo el último programa devuelve el código de salida. Guarde la salida de un programa en una variable con `|| exit 126` (o `|| exit 2` en **Only if**) en lugar de enviarla directamente por un pipe a otro comando.
- **Sintaxis del shell:** `&&` y `||` no funcionan en `nu`, en `elvish` ni en Windows PowerShell 5. En PowerShell, termine con `exit 1` cuando no deba iniciarse ninguna ejecución.
- **Frecuencia de la condición:** Una condición **Only if** se ejecuta antes de cada ejecución, así que en un evento de comprobación puede ejecutarse en cada intervalo. **Run Now** no consulta la condición.

### Escribir comandos en YAML con `|` {#write-commands-in-yaml-with-}

En un archivo YAML de automatización, escriba una comprobación o una condición detrás de un bloque escalar literal (`check: |` o `only_if: |`):

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

Un bloque literal mantiene intactos las comillas, los dos puntos, los caracteres `#` y los saltos de línea. Sin `|`, YAML interpreta los dos puntos como pares clave-valor y `#` como comentarios, lo que rompe silenciosamente los comandos de shell o hace que el archivo sea rechazado.

### Qué recibe el agente de una comprobación {#what-the-agent-receives-from-a-check}

Cuando una comprobación inicia una ejecución de agente, LeapMux combina la salida estándar y el error estándar de la comprobación y los pasa al agente marcados como datos. Las ejecuciones en terminal no reciben la salida de la comprobación.

- LeapMux recorta la salida a 4096 bytes (4 KB) para que un comando con mucha salida no llene el contexto.
- Imprima solo los datos que el agente necesita, como un código de estado, un punto de montaje o la URL de una ejecución.
- **Nunca imprima texto escrito por terceros** (como cuerpos de issues, comentarios de pull requests o cuerpos de respuestas HTTP no confiables) desde una comprobación. Marcar la salida de una comprobación como datos no impide que una instrucción oculta influya en un agente. Consulte [Modelo de confianza](/docs/security/trust-model/#content-that-you-did-not-write).

## Ejemplos probados {#tested-examples}

Los comandos POSIX siguientes se probaron en `sh`, `bash` y `zsh -f`, y los comandos de Fish en `fish`. Los ejemplos de PowerShell están escritos para PowerShell 7 (`-SkipHttpErrorCheck` no existe en Windows PowerShell 5).

### Only if: pull requests abiertos de Dependabot {#only-if-open-dependabot-pull-requests}

Termina con el código `0` cuando hay al menos un pull request abierto de Dependabot, con `1` cuando no hay ninguno y con `2` cuando `gh` falla, para no ocultar nunca los errores:

```sh
# sh, bash y zsh. La primera línea se detiene con 2, de modo que un error de gh es un error aquí.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Comprobación: un endpoint web que debe responder 200 {#check-a-web-endpoint-that-must-answer-200}

Distingue un error de transporte (`exit 126`) de una respuesta HTTP distinta de 200 (`exit 1`):

```sh
# sh, bash y zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### Comprobación: uso del disco en el Worker {#check-disk-usage-on-the-worker}

```sh
# sh, bash, zsh y fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Comprobación: fallo de CI en `main` {#check-failed-ci-on-main}

Usa el inicio de sesión habitual de `gh` en el Worker. Termina con el código `0` mientras CI sigue ejecutándose o cuando un pull request abierto de esta automatización (`automation/ci-*`) ya espera revisión, y termina con el código `126` si `gh` falla:

```sh
# sh, bash y zsh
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
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## Páginas relacionadas {#related}

- [Crear una automatización](/docs/automations/create-an-automation/): combine eventos, retrasos aleatorios y condiciones.
- [Ejecuciones, limpieza y cambios hechos por agentes](/docs/automations/runs/): vea cómo funcionan las ejecuciones superpuestas y cuándo las ejecuciones fallidas o sin resolver consecutivas pausan una automatización o un evento de comprobación.
- [Modelo de confianza](/docs/security/trust-model/): límites de seguridad de los comandos de comprobación y de su salida.
