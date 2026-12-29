---
title: "Obtener una segunda opinión"
description: "Haga que un agente de otra empresa revise un cambio antes de fusionarlo: en la aplicación, con la skill /leapmux-review o en un script que valida la respuesta."
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

Un agente que revisa su propio cambio suele pasar por alto dos veces el mismo error. Esta guía muestra cómo hacer que un segundo agente, con un modelo de otra empresa, lea el cambio e informe de lo que está mal.

En el ejemplo, Claude Code escribió el cambio y Codex lo revisa.

## Antes de empezar {#before-you-begin}

- Un cambio en una rama, confirmado o no.
- Un segundo agente que funcione en LeapMux. Consulte [Agentes compatibles](/agents/).

## En la aplicación {#in-the-app}

1. Seleccione la pestaña del agente que escribió el cambio. Así, un agente nuevo se inicia en la misma carpeta.
2. Haga clic en **New Agent** en la barra de pestañas. Conserve **Use Current State**, para que el revisor vea los mismos archivos.
3. Seleccione Codex debajo del campo de mensaje.
4. Haga clic en **More Agent Options** (**…**). En la lista **Settings**, abra **Permissions** y seleccione **Read Only**. De este modo, Codex le pregunta antes de modificar un archivo. Con otro agente, conserve un modo que le pregunte.
5. Escriba la tarea y haga clic en **Send**:

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. Lea el informe y compruebe cada problema en el código. Un revisor también puede equivocarse.
7. Seleccione en el chat una observación correcta y haga clic en **Copy**. Péguela en el composer del primer agente y pida la corrección.
8. Cierre la pestaña del revisor. La carpeta y el cambio se conservan.

## Con la skill {#with-the-skill}

El agente que escribió el cambio puede iniciar el revisor por sí mismo. [Instale las Agent Skills](/docs/cli/agent-skills/) y envíe este mensaje en la pestaña de ese agente:

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

El revisor se abre como pestaña hija. Su agente lo espera, contrasta con el código cada problema señalado y le indica cuáles son reales.

Para ejecutar en paralelo dos revisores de distintos proveedores de modelos y combinar sus hallazgos, pase `--reviewers 2` (o repita `--provider`):

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

Para usar un [rol](/docs/workspace/shared-memory/#give-an-agent-a-role) que defina sus revisores e instrucciones preferidos, pase `--role <role>` (con `--reviewers <n>` para limitar cuántos agentes listos para usar del rol se abren):

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## Desde un script {#from-a-script}

Un script necesita una respuesta que pueda leer. Con `--output-schema`, LeapMux valida la respuesta con un JSON Schema. Cuando la respuesta no se ajusta al esquema, LeapMux vuelve a preguntar al agente, dos veces como máximo.

Ejecute estos comandos en una pestaña de terminal de LeapMux, en la carpeta del cambio. LeapMux define allí `LEAPMUX_DIR` e indica a Git que ignore la carpeta `tmp` de ese directorio. Primero, escriba el esquema:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Después, inicie el revisor y espere su respuesta:

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

El comando muestra la respuesta JSON y termina con el código `0`. Sin `--provider`, `--model`, `--effort` ni `--permissions`, `leapmux agent open` usa sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults). Termina con el código `6` cuando se agota el tiempo, cuando el revisor espera su aprobación o cuando ninguna respuesta se ajustó al esquema. En ese caso, consulte qué necesita el revisor:

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

Responda al revisor o dele más tiempo. Después, pida de nuevo la respuesta, porque LeapMux valida una respuesta solo mientras un comando la espera:

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

Al final, cierre el revisor. `--worktree keep` garantiza que se conserven la carpeta y la rama:

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` muestra más esquemas, por ejemplo, para la revisión de un plan.

## Siguientes pasos {#next-steps}

- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): envíe sus propios comentarios sobre líneas concretas.
- [Ejecutar agentes desde CI](/docs/guides/run-in-ci/): ejecute un agente desde un trabajo de CI.
- [Agent Skills](/docs/cli/agent-skills/): consulte a varios agentes sobre una decisión difícil con `/leapmux-council`.
