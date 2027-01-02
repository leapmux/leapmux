---
title: "Esperar a agentes, terminales y eventos"
description: "Continúe un script cuando un agente responda, pregunte o termine, cuando finalice un comando de terminal o cuando ocurra un evento en sus espacios de trabajo."
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

A menudo, un script debe esperar: la respuesta de un agente, el final de una compilación o una pregunta. Los comandos de esta página esperan sin un bucle con `sleep`, porque LeapMux avisa al comando cuando ocurre algo.

| Qué espera | Qué debe usar |
| --- | --- |
| La respuesta a un mensaje | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| Varios agentes que trabajan al mismo tiempo | [`leapmux agent wait`](#wait-for-several-agents) |
| Un programa en una pestaña de terminal | [`leapmux terminal wait`](#wait-for-a-terminal) |
| Un programa sin terminal, y su código de salida | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| Cualquier evento en sus espacios de trabajo | [`leapmux events`](#follow-events) |

Los ejemplos se ejecutan en una pestaña de LeapMux. En su propia terminal, primero [elija dónde se abren las pestañas nuevas](/docs/cli/cli-guide/#where-a-new-tab-opens). Sustituya `npm test` por el comando de su proyecto.

## Preguntar a un agente y esperar la respuesta {#ask-an-agent-and-wait-for-the-reply}

1. Inicie un agente y guarde su ID:

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. Envíe un mensaje y espere:

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

Si el agente ya está trabajando cuando usted envía el mensaje, el mensaje espera en la cola hasta que termine el turno en curso. El comando muestra la última respuesta del agente. Con `--all`, muestra todas las respuestas. Indique siempre `--timeout`, porque, de lo contrario, el comando espera sin límite.

El código de salida indica al script qué ocurrió:

| Código de salida | Qué ocurrió | Qué hacer |
| --- | --- | --- |
| 0 | El agente terminó su turno, y la respuesta está en la salida estándar. | Continúe. |
| 5 | El agente ya esperaba una respuesta, por lo que el comando no envió su mensaje. | Responda al agente y vuelva a enviar el mensaje. |
| 6 | Se agotó el tiempo, el agente le pregunta algo o su turno falló. | No vuelva a enviar el mensaje. Examine `leapmux agent requests "$A"` y `leapmux agent messages "$A"`. |

`leapmux agent open --wait "Run npm test."` hace ambos pasos en un solo comando. Con `-q`, muestra el ID del agente en lugar de la respuesta, cuando termina la espera.

### Obtener la respuesta en JSON {#get-the-reply-as-json}

Un script no puede depender de texto libre. Proporcione al comando un [JSON Schema](https://json-schema.org/), y el comando aceptará solo una respuesta que lo cumpla:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

Si una respuesta no cumple el esquema, el comando envía los errores al agente y espera una respuesta nueva, como máximo dos veces. `--schema-retries` cambia este número, hasta 10. Si ninguna respuesta cumple el esquema, el comando termina con el código 6.

`$LEAPMUX_DIR` es [una carpeta para este tipo de archivos](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) que LeapMux define en cada pestaña.

## Esperar a varios agentes {#wait-for-several-agents}

Inicie los agentes con sus tareas y espere al primero que necesite su intervención:

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

Observe **REASON** en cada fila con `true`:

- **`idle`:** El agente terminó. Lea su respuesta con `leapmux agent messages <agent>` y no lo incluya en la siguiente espera.
- **`request`** o **`waiting_for_user`:** El agente le pregunta algo. Muestre la pregunta con `leapmux agent requests <agent>`. Respóndala con `leapmux agent approve`, `leapmux agent deny` o `leapmux agent answer`, y vuelva a esperar. Mientras no responda, la siguiente espera termina de inmediato por la misma solicitud.

Sin `--any`, el comando espera hasta que cada agente llegue a uno de estos estados. Para esperar un solo estado, añada `--until`, por ejemplo, `--until idle`. [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) enumera los estados.

En una pestaña de agente, `leapmux agent wait children` espera a todos los agentes que inició este agente. Un agente no puede esperarse a sí mismo.

## Esperar a una terminal {#wait-for-a-terminal}

Use una pestaña de terminal cuando quiera observar el programa o cuando el programa necesite una pantalla. Primero, abra una:

```sh
T=$(leapmux terminal open -q)
```

Cada una de las siguientes esperas termina con el código 6 si antes se agota su `--timeout`.

### Esperar una línea de texto {#wait-for-a-line-of-text}

Este comando inicia un servidor de desarrollo y termina cuando una línea contiene `Local:`. El servidor sigue en ejecución:

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

La espera examina solo la salida que sigue a su comando. Omite el texto que la terminal mostraba antes y también la propia línea del comando. Por tanto, puede volver a ejecutar el mismo comando o terminar cada comando con el mismo marcador, como `echo DONE`. `--regex` acepta un patrón, como `'^Local:'`.

Si otro programa sigue en ejecución en la terminal, su salida también cuenta.

Para examinar también el texto que una terminal ya muestra, use `leapmux terminal wait "$T" --text 'Local:'`.

### Esperar el final de un programa {#wait-for-the-end-of-a-program}

El comando debe finalizar el shell con `exit`. Así, la espera muestra el código de salida del programa:

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

El código de salida del propio `terminal wait` es 0 cuando el shell finalizó, aunque las pruebas hayan fallado. Por tanto, un script debe comprobar `$CODE`. Si no necesita una pestaña, use [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program), que devuelve el código de salida del programa.

### Esperar a que cambie la pantalla {#wait-until-the-screen-changes}

Use esta espera para un programa que se controla con teclas individuales. Este ejemplo escribe `h`, que muestra la ayuda de muchos servidores de desarrollo. La posición guardada garantiza que no se pierda la salida que llega antes de que empiece la espera:

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## Seguir los eventos {#follow-events}

`leapmux events` muestra una línea por cada cosa que ocurre: se abre una pestaña, un agente termina su turno o hace una pregunta, finaliza un programa en una terminal. Se ejecuta hasta que usted presione `Ctrl+C`.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` selecciona eventos por nombre o una familia, como `agent`, `terminal` o `automation` (`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`). [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) los enumera todos.
- `--workspace` limita los eventos a un espacio de trabajo, que también puede estar archivado. `--tab` los limita a una pestaña.
- `--limit 1` finaliza el comando después del primer evento que selecciona `--kind`, y `--timeout` lo finaliza después de un tiempo.
- `--json` muestra una línea de JSON por cada evento. Los campos están en `.data`, como `.data.kind`, `.data.tab_id` y `.data.summary`.
- Los eventos con un nombre como `stream.ready` o `stream.gap` informan sobre la propia conexión. Con `--kind`, se escriben en la salida de error estándar, para que su script lea solo los eventos que seleccionó.

`leapmux events` muestra solo cambios. Para leer el estado actual, use `leapmux tree` o `leapmux agent list`.

### Continuar después de una interrupción {#continue-after-an-interruption}

Con `--checkpoint`, el comando guarda su posición en un archivo. La siguiente ejecución con el mismo archivo y el mismo `--kind` empieza en ese punto y muestra lo que ocurrió entretanto:

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- Añada `--snapshot` para mostrar los eventos pendientes y terminar a continuación. Esto es útil para un script que se ejecuta a horas fijas.
- LeapMux conserva los eventos de los agentes y las terminales durante 7 días, y como máximo 4096 por cada pestaña. Si su script se detiene durante más tiempo, puede perder eventos. En ese caso, el comando informa de `stream.gap`.
- Un evento puede llegar dos veces si el script se detiene mientras el comando guarda su posición. Los campos `journal_id`, `tab_stream_id` y `sequence` son iguales en ambos.

## Repetir un comando de forma segura {#repeat-a-command-safely}

Cuando la conexión se interrumpe durante un comando, usted no sabe si el agente recibió su mensaje. Con `--request-id`, puede volver a ejecutar el mismo comando. En ese caso, LeapMux devuelve el resultado de la primera ejecución y no envía nada dos veces:

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

Esto funciona con `agent send`, `agent open`, `agent fork` y `terminal run`. Se aplican tres reglas:

- Use un ID nuevo para cada mensaje nuevo. El mismo ID con otro texto falla con `conflict`.
- Repita el comando si falló con el código de salida 7. El Hub o la máquina no estaban disponibles, y un nuevo intento puede funcionar.
- Para un mensaje que programa con `--at`, indique una hora absoluta, como `2026-12-24T09:00:00Z`. Una hora relativa, como `+10m`, es distinta en cada ejecución.

Sin `--request-id`, LeapMux elige un ID y lo muestra en el mensaje de error. `leapmux agent request-status <agent> <request-id>` muestra qué ocurrió con un mensaje.

## Si algo sale mal {#if-something-goes-wrong}

### Es posible que un agente no se haya iniciado {#an-agent-possibly-did-not-start}

Cuando la conexión se interrumpe mientras se ejecuta `agent open` o `agent fork`, el mensaje muestra un comando para comprobar el inicio:

1. Ejecute el comando `leapmux agent launch-status …` del mensaje.
2. Si muestra `ready`, el agente existe. Si muestra `pending`, el agente todavía se está iniciando. Si muestra `refused`, el agente no se inició, y la salida indica el motivo.
3. Si muestra `unknown`, la máquina aún no sabe nada de la solicitud, pero la solicitud todavía puede llegar. Ejecute el comando de reintento del mensaje. Usa el mismo ID de solicitud, de modo que no se inicia un segundo agente.

El mensaje no muestra ningún comando de reintento cuando usted usó `--file`, `--attach`, `--output-schema` o la entrada estándar. En ese caso, vuelva a comprobar el estado un poco más tarde.

### La espera termina de inmediato {#the-wait-ends-at-once}

- **`leapmux agent wait`:** Un agente ya cumple la condición. Por ejemplo, todavía espera la respuesta a una pregunta.
- **`--text` de `leapmux terminal wait`:** La pantalla ya muestra el texto. Para esperar solo la salida de un comando nuevo, inicie el comando con [`leapmux terminal run --wait`](#wait-for-a-line-of-text).

## Páginas relacionadas {#related}

- [Comandos dentro de una pestaña](/docs/cli/inside-a-tab/): envíe una notificación al usuario y muestre el progreso en una pestaña.
- [Referencia de la CLI](/docs/reference/cli-reference/#exit-codes): todos los códigos de salida y qué hacer.
- [Ejecutar agentes desde CI](/docs/guides/run-in-ci/): un trabajo completo.
