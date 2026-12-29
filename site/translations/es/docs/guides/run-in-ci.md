---
title: "Ejecutar agentes desde CI"
description: "Compile y pruebe un commit en su propia máquina desde CI, haga que un agente revise el cambio y que el trabajo falle si falla la compilación o la revisión."
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

En esta guía, creará un trabajo de GitHub Actions que usa una de sus propias máquinas. El trabajo compila y prueba allí un commit y, después, un agente revisa el cambio. El trabajo falla cuando fallan las pruebas o cuando el agente encuentra un error grave.

Puede usar los mismos comandos en cualquier otro sistema de CI. Si solo quiere que un agente se ejecute según un horario o cuando falle un comando de comprobación en su propia máquina, use una [automatización](/docs/automations/) en lugar de un ejecutor de CI externo.

## Antes de empezar {#before-you-begin}

- Un [Hub al que pueda acceder el runner de CI](/docs/guides/host-a-hub/) por HTTPS. Los ejemplos usan `https://hub.example.com`.
- Un administrador de este Hub, que crea un token en el paso 1.
- Una de sus máquinas, conectada a este Hub como [Worker](/docs/machines/workers/). El Worker es el programa que ejecuta los agentes en ella. En los ejemplos, la máquina se llama `build-box`. Tiene:
  - Claude Code, instalado y con la sesión iniciada
  - Un clon del repositorio en `/srv/app`, donde `git fetch` funciona sin contraseña
  - Una carpeta `/srv/ci`, en la que puede escribir la cuenta que ejecuta LeapMux
- Un espacio de trabajo con el título `CI`, que debe crear en la aplicación con la cuenta propietaria de `build-box`.

{{< callout type="warning" >}}
El trabajo ejecuta comandos en su máquina con los mismos permisos que usted. Úselo solo para commits de personas en las que confía, y nunca para pull requests de forks.
{{< /callout >}}

## 1. Crear un token {#1-create-a-token}

Un token pertenece a una sola cuenta y da acceso solo a los Workers y espacios de trabajo de esa cuenta. Un administrador del Hub lo crea para la cuenta propietaria de `build-box`. En este ejemplo, esa cuenta es `alice`.

En un equipo con un navegador web, el comando `leapmux` y `jq`, el administrador ejecuta estos comandos en una ventana de terminal nueva fuera de LeapMux:

```sh
export LEAPMUX_CONTROL_CONFIG_DIR="$(mktemp -d)"
leapmux auth login --hub https://hub.example.com \
  --scope "admin:users workspace:write agent:write worker:exec git:read"
leapmux admin api-token issue alice --hub https://hub.example.com \
  --installation-name "CI of app" --ttl 7776000 \
  --scope "workspace:write agent:write worker:exec git:read" --json |
  jq -r '.data.access_token // .error.message'
leapmux auth logout --hub https://hub.example.com
```

Es posible que el tercer comando vuelva a abrir el navegador para comprobar la identidad del administrador. Después, muestra el token una sola vez, o el motivo del fallo. El último comando cierra la sesión del administrador, y el token sigue siendo válido.

- La primera línea crea una carpeta nueva y vacía para este inicio de sesión. Sin ella, este inicio de sesión sustituye al habitual.
- El inicio de sesión necesita todos los permisos del token, porque nadie puede conceder más de los que tiene.
- `--ttl 7776000` hace que el token sea válido durante 90 días, y el máximo es de {{< duration absolute-cap >}}. El token no se renueva automáticamente, así que cree uno nuevo antes de que caduque.

Guarde el token como el secreto `LEAPMUX_TOKEN` del repositorio en GitHub.

## 2. Añadir el trabajo {#2-add-the-job}

Guarde este archivo como `.github/workflows/check.yaml`. Cambie los valores de `env`, el comando de compilación y el texto para el agente:

```yaml
name: Build and review
on:
  push:
    branches-ignore: [main]

jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    env:
      LEAPMUX_HUB: https://hub.example.com
      WORKER: name:build-box
      REPO: /srv/app
      CHECKOUT: /srv/ci/${{ github.run_id }}-${{ github.run_attempt }}
    steps:
      - name: Install LeapMux and sign in
        env:
          LEAPMUX_TOKEN: ${{ secrets.LEAPMUX_TOKEN }}
        run: |
          curl -fsSL https://leapmux.dev/install.sh | sh
          export LEAPMUX_CONTROL_CONFIG_DIR="$RUNNER_TEMP/leapmux"
          printf '%s' "$LEAPMUX_TOKEN" |
            "$HOME/.local/bin/leapmux" auth login --hub "$LEAPMUX_HUB" --with-token
          echo "LEAPMUX_CONTROL_CONFIG_DIR=$LEAPMUX_CONTROL_CONFIG_DIR" >> "$GITHUB_ENV"
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Check out the commit on the Worker
        run: |
          leapmux worker exec "$WORKER" --dir "$REPO" -- git fetch origin main "$GITHUB_SHA"
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree add --detach "$CHECKOUT" "$GITHUB_SHA"

      - name: Build and test
        run: |
          leapmux worker exec "$WORKER" --dir "$CHECKOUT" --timeout 30m -- \
            bash -lc 'npm ci && npm test'

      - name: Review the change
        run: |
          AGENT=$(leapmux agent open --provider claude --permissions smart -q \
            --worker "$WORKER" --workspace title:CI --dir "$CHECKOUT" \
            --title "Review $GITHUB_RUN_ID" \
            --request-id "open-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT")
          echo "AGENT=$AGENT" >> "$GITHUB_ENV"
          cat > schema.json <<'JSON'
          {
            "type": "object",
            "required": ["blocking", "summary"],
            "properties": {
              "blocking": { "type": "boolean" },
              "summary": { "type": "string" }
            }
          }
          JSON
          leapmux agent send "$AGENT" --wait --timeout 15m --output-schema schema.json \
            --request-id "review-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
            "Review the change from origin/main to HEAD. Do not change files. Set blocking to true only for a bug that must be fixed before the merge." \
            > review.json
          cat review.json
          jq -e '.blocking | not' review.json

      - name: Clean up
        if: always()
        run: |
          [ -z "$AGENT" ] || leapmux agent close "$AGENT" --worktree keep --allow-busy || true
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree remove --force "$CHECKOUT"
```

Envíe una rama al repositorio remoto. El trabajo muestra la salida de las pruebas y la revisión en formato JSON. Mientras el agente trabaja, también aparece como una pestaña en el espacio de trabajo `CI`.

## Cómo funciona el trabajo {#how-the-job-works}

- **`worker exec` devuelve el código de salida del programa.** Por eso, si falla una prueba, falla el paso.
- **El commit recibe su propia carpeta en el Worker.** Dos trabajos pueden ejecutarse al mismo tiempo, y su clon en `/srv/app` permanece intacto.
- **La respuesta se comprueba.** Con `--output-schema`, la respuesta es JSON con la forma del esquema; de lo contrario, el comando falla. `jq -e` hace que falle el paso cuando `blocking` es `true`.
- **Nadie responde a las preguntas.** Si el agente solicita una aprobación, `agent send` se detiene con el código de salida 6. Con `--permissions smart`, el agente pregunta con menos frecuencia. Consulte [Permisos y aprobaciones](/docs/agents/permissions/).
- **El token sigue siendo válido.** El trabajo no ejecuta `leapmux auth logout`, porque ese comando invalida el token para todos los trabajos posteriores.

Cualquier persona que tenga el token puede ejecutar programas en todos los Workers de la cuenta a la que pertenece el token. Asigne a cada repositorio su propio token, para poder revocar uno solo. Para revocar un token, inicie sesión en LeapMux en un navegador con la cuenta del token (`alice`), abra **Preferences → Apps** y haga clic en **Revoke** junto al nombre del token, `CI of app`. Una contraseña nueva para esta cuenta también invalida todos sus tokens.

## Si algo sale mal {#if-something-goes-wrong}

| Código de salida | Causa | Qué hacer |
| --- | --- | --- |
| 3 | El token ha caducado, se ha revocado o carece de un permiso. | Cree un token nuevo. |
| 4 | La cuenta del token no tiene ningún Worker `build-box` o ningún espacio de trabajo `CI`. | Compruebe los nombres y la cuenta. |
| 6 | El agente hizo una pregunta, se agotó el tiempo o ninguna respuesta se ajustó al esquema. | Abra la pestaña en el espacio de trabajo `CI` mientras se ejecuta el trabajo, o asigne al agente una tarea más clara. |
| 7 | El Worker está sin conexión. | Inícielo y ejecute de nuevo el trabajo. |

- **El error es `version_mismatch`:** El trabajo instala la versión más reciente de LeapMux, y su Hub o `build-box` tiene una anterior. [Actualice ambos](/docs/self-hosting/upgrade-backup-remove/). Para mantener el trabajo en la versión de su Hub, defina [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command) para el script de instalación. Una versión preliminar desaparece cuando se publican tres más recientes, por lo que esta solución es duradera solo con una versión estable.
- **El Worker no encuentra `npm`:** `bash -lc` lee el perfil de la cuenta. Añada allí el programa al `PATH`.
- **`git fetch` falla:** La cuenta del Worker necesita su propio acceso al repositorio, por ejemplo, una clave de despliegue (deploy key).

## Siguientes pasos {#next-steps}

- [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/): más formas de esperar a un agente.
- [Ejecutar comandos en otra máquina](/docs/cli/remote-commands/): copie archivos y distinga entre un programa que falla y una conexión que falla.
- [Referencia de la CLI](/docs/reference/cli-reference/#exit-codes): todos los códigos de salida.
