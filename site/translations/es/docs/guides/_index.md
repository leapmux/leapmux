---
title: "Guías"
description: "Guías completas: ejecutar agentes en paralelo o desde CI, revisar un cambio, corregir una página, probar ramas juntas, alojar un Hub o crear una aplicación."
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

Cada guía explica una tarea de principio a fin. Si todavía no ha iniciado un agente en LeapMux, empiece por [Inicio rápido](/docs/getting-started/quick-start/).

## Trabajar con sus agentes {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="Ejecutar agentes en paralelo" icon="view-grid" subtitle="Reparta una tarea entre dos agentes, cada uno en su propio worktree, y fusione los resultados." >}}
  {{< card link="/docs/guides/review-a-change/" title="Revisar un cambio y enviar comentarios" icon="document-text" subtitle="Lea el diff, devuelva líneas concretas con un comentario y confirme los cambios." >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="Señalar un elemento de la página para corregirlo" icon="globe-alt" subtitle="Haga clic en lo que está mal en su servidor de desarrollo y envíelo al agente." >}}
  {{< card link="/docs/guides/second-opinion-review/" title="Obtener una segunda opinión" icon="users" subtitle="Pida a un agente de otra empresa que revise el cambio." >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="Verificar el trabajo en paralelo antes de fusionarlo" icon="check-circle" subtitle="Pruebe los cambios combinados de varias ramas sin modificarlas." >}}
{{< /cards >}}

## Automatizar y alojar {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="Crear una automatización" icon="clock" subtitle="Ejecute un agente según un horario o cuando falle una comprobación en sus propias máquinas." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="Automatizar tareas periódicas con roles" icon="sparkles" subtitle="Combine roles de repositorio, valores predeterminados de inicio, memoria compartida y automatizaciones para CI, resúmenes y clasificación de pull requests." >}}
  {{< card link="/docs/guides/run-in-ci/" title="Ejecutar agentes desde CI" icon="refresh" subtitle="Compile en su propia máquina y obtenga la revisión de un agente en un trabajo de CI." >}}
  {{< card link="/docs/guides/host-a-hub/" title="Alojar un Hub en su servidor" icon="server" subtitle="De un servidor Linux vacío a HTTPS, un administrador y dos Workers." >}}
  {{< card link="/docs/guides/build-an-app/" title="Crear una aplicación basada en LeapMux" icon="code" subtitle="Registre su propia aplicación, obtenga un token y haga una primera llamada." >}}
{{< /cards >}}
