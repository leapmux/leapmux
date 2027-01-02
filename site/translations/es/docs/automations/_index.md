---
title: "Automatizaciones"
description: "Ejecute agentes o comandos de terminal según un horario o si falla una comprobación. Revise las ejecuciones y la limpieza y restaure cambios de agentes."
type: docs
weight: 5
sidebar:
  open: false
source_blob: 0a06b7f5217adb1f038ae307f4c934bcc0e262c1
---

Una automatización (**Automation**) inicia un agente o ejecuta un comando de terminal en una de sus máquinas. Un horario, una comprobación o un webhook pueden iniciar una ejecución. Cada automatización tiene su propio espacio de trabajo en la barra lateral izquierda y mantiene una lista de sus ejecuciones.

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="Crear una automatización" icon="clock" subtitle="Elija la máquina, la carpeta, la programación o comprobación, la condición y las opciones de notificación." >}}
  {{< card link="/docs/automations/checks/" title="Comprobaciones y condiciones" icon="terminal" subtitle="Escriba comandos de comprobación y condiciones Only if con los códigos de salida, los shells y los ejemplos probados correctos." >}}
  {{< card link="/docs/automations/runs/" title="Ejecuciones, limpieza y cambios hechos por agentes" icon="collection" subtitle="Inspeccione las ejecuciones, controle cuántas permanecen en el disco y restaure los cambios hechos por los agentes." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="Automatizar tareas periódicas con roles" icon="sparkles" subtitle="Guía completa que combina roles de repositorio, valores predeterminados de inicio, memoria compartida y tres ejemplos de automatizaciones en YAML." >}}
{{< /cards >}}
