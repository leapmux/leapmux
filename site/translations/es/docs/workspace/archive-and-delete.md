---
title: "Archivar o eliminar un espacio de trabajo"
description: "Archive un espacio de trabajo para conservar sus historiales, o elimínelo. Vea qué queda en el disco, qué ocurre con su memoria y cómo recuperarlo."
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

Cuando termine un trabajo, archive o elimine su espacio de trabajo. Esta página compara ambas opciones y muestra qué conserva cada una.

## Archivar o eliminar {#archive-or-delete}

Archive un espacio de trabajo cuando quiera conservar sus historiales. Elimínelo cuando no los necesite.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes y terminales en ejecución | Se detienen | Se detienen |
| Pestañas, historiales y disposición | Se conservan en modo de solo lectura | Se pierden |
| [Chats paralelos](/docs/agents/side-chats/#find-a-side-chat-again) | Se conservan | Se conservan durante 30 días después de su última pregunta. Elimínelos en **All**, en la pestaña **Side Chats**. |
| Entradas de la [memoria compartida](/docs/workspace/shared-memory/) | Se conservan, pero ningún agente las recibe | Usted decide |
| Archivos, ramas y worktrees | Permanecen en el disco | Permanecen en el disco, excepto una carpeta Scratch que usted decida eliminar |
| Forma de recuperarlo | **Unarchive** | Ninguna |

{{< callout type="warning" >}}
La eliminación de un espacio de trabajo no se puede deshacer.
{{< /callout >}}

1. Abra el menú **`⋯`** del espacio de trabajo.
2. Seleccione **Archive** o **Delete**.
3. Confirme la acción en el cuadro de diálogo.

También puede arrastrar el espacio de trabajo a la sección **Archived**. Se abre el mismo cuadro de diálogo.

Si una máquina está sin conexión en ese momento, sus agentes y terminales se detienen cuando vuelve a conectarse.

## Continuar un espacio de trabajo archivado {#continue-an-archived-workspace}

Un espacio de trabajo archivado pasa a la sección **Archived**. Puede leer sus historiales, pero no puede enviar un mensaje, abrir una pestaña ni cambiar de rama.

Para continuar el trabajo, seleccione **Unarchive** en el menú del espacio de trabajo. LeapMux vuelve a iniciar sus agentes y reanuda las colas de estos, excepto los agentes de [ejecuciones de automatizaciones](/docs/automations/runs/) terminadas, que permanecen detenidos. En el espacio de trabajo de una automatización, desarchivar quita solo la pausa causada al archivar; cualquier otra pausa se mantiene. El turno que se detuvo al archivar no continúa, así que indique al agente que siga. Para iniciar un shell nuevo en una terminal, presione `Enter` en ella.

El menú **`⋯`** situado junto a **Archived** tiene dos comandos más. **Unarchive All** restaura todos los espacios de trabajo archivados. **Empty Archive…** elimina todos los espacios de trabajo archivados, elimina cualquier automatización perteneciente a un espacio de trabajo archivado y pasa las entradas de estos en la memoria compartida a **Deleted**. Al eliminar un único espacio de trabajo de una automatización, también se elimina esa automatización y se detienen sus programaciones y comprobaciones.

## Decidir qué se elimina junto con el espacio de trabajo {#decide-what-a-deletion-takes-with-it}

Al eliminar un espacio de trabajo, el cuadro de diálogo le pregunta por dos elementos, si el espacio de trabajo los tiene:

- **Sus entradas en la memoria compartida.** Muévalas a un repositorio del espacio de trabajo o elimínelas. Las entradas eliminadas permanecen en **Deleted**, dentro de la memoria, durante {{< duration account-store-retention >}}. Las instrucciones del espacio de trabajo desaparecen con él.
- **Su [carpeta Scratch](/docs/agents/start-an-agent/#work-without-a-project).** Una casilla permite eliminar también la carpeta. Esta opción elimina todos los archivos de la carpeta, y la acción no se puede deshacer. La eliminación también detiene todos los [chats paralelos](/docs/agents/side-chats/) que todavía están respondiendo en la carpeta. La casilla no aparece mientras la máquina está sin conexión.

Un espacio de trabajo eliminado deja sus worktrees en el disco. Para eliminarlos, consulte [Limpiar los worktrees antiguos](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees).

## Usar la línea de comandos {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` elimina también las entradas del espacio de trabajo. Para conservar algunas, muévalas antes con `leapmux memory move <entry> --to repository`.

## Páginas relacionadas {#related}

- [Espacios de trabajo](/docs/workspace/workspaces/): cree un espacio de trabajo y encuéntrelo en la barra lateral.
- [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/): los demás eventos que hacen que se detenga un agente.
- [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/): elimine los archivos de trabajos antiguos.
