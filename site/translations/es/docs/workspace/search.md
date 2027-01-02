---
title: "Búsqueda"
description: "Busque en chats, código, artefactos, memoria compartida, borradores de comentarios de revisión y automatizaciones en sus máquinas, o texto en una pestaña."
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

LeapMux indexa sus chats, los artefactos y el código de sus espacios de trabajo en cada Worker, y busca directamente en la memoria compartida, los borradores de comentarios de revisión y las automatizaciones en cada Worker. Esta página explica cómo abrir la búsqueda global, acoplar el panel de búsqueda junto a sus tiles, buscar texto dentro de una pestaña, escribir filtros de consulta y gestionar los índices locales.

## Abrir la búsqueda global {#open-global-search}

Presione `⇧⌘F` en macOS o `Ctrl+Shift+F` en Windows y Linux para abrir **Global Search**. En Windows y Linux, una terminal que tiene el foco usa `Ctrl+Shift+F` para buscar dentro de la terminal.

También puede abrir **Global Search** de otras dos formas:

- Abra la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⇧⌘P` / `Ctrl+Shift+P`), escriba cualquier texto y seleccione **Search Everything for “…”**.
- En un teléfono o una pantalla estrecha, toque el botón **Search** de la barra superior.

**Global Search** empieza en el ámbito **This workspace**. Cambie el selector de ámbito a **Everywhere** para buscar en todos los espacios de trabajo y Workers en línea.

- Use las pestañas de categoría (**All**, **Chats**, **Files**, **Artifacts**, **Memory**, **Reviews**, **Automations**) para centrarse en un solo tipo de resultado. **Chats** incluye los intentos anteriores de conmutación por error de pestañas abiertas, etiquetados como **Earlier attempt**, y **Reviews** busca coincidencias en borradores de comentarios de archivos, diffs, citas, artefactos, chats, terminales y nombres de archivos adjuntos.
- Filtre por Worker o alterne entre **Best match** y **Newest** con los menús situados junto al selector de ámbito.
- Use `↑` y `↓` para recorrer los resultados e inspeccionar el panel de vista previa.
- Presione `Enter` para abrir el resultado seleccionado. Presione `⌘Enter` / `Ctrl+Enter` o haga clic en **Dock Search** para mover los resultados a un panel acoplado junto a sus tiles.

### Comparar búsquedas {#compare-searches}

En Global Search o en el panel acoplado, haga clic en **Open in Tab** para copiar la consulta y sus filtros a una pestaña Search. Repita la operación con otra consulta y coloque las pestañas en tiles distintos. Cada pestaña conserva sus propios resultados y su selección. Al volver a cargar la ventana, se borran las consultas y los resultados.

### Acoplar el panel de búsqueda junto a sus tiles {#dock-search-beside-your-tiles}

El panel acoplado **Search** permanece local en la ventana actual y no cambia la disposición en sus otros dispositivos.

- Arrastre el separador situado junto al panel acoplado para cambiar el tamaño del panel.
- Haga clic en **Previous** y **Next** (o presione `Shift+F4` y `F4`) para recorrer los resultados manteniendo abierto el archivo, el chat o el artefacto activo junto a la lista.
- Haga clic en **Close** para ocultar el panel acoplado.

## Buscar dentro de una pestaña {#find-inside-one-tab}

Presione `⌘F` en macOS o `Ctrl+F` en Windows y Linux para abrir la barra **Find** dentro de la pestaña activa. En Windows y Linux, una terminal que tiene el foco recibe `Ctrl+F` directamente; presione `Ctrl+Shift+F` para abrir **Find** en esa terminal.

Cada tipo de pestaña mantiene su propia barra Find y sus interruptores de coincidencia (**Case**, **Whole Word** y **Regex**):

- **Chats:** Busca en todo el historial en el Worker, incluidos los mensajes que todavía no se han cargado en la vista de desplazamiento y las salidas contraídas de herramientas. Las marcas de coincidencia aparecen en el riel de desplazamiento y, al hacer clic en **Search Everywhere**, la consulta pasa a **Global Search**.
- **Archivos:** Busca en todo el archivo en el Worker y resalta las coincidencias visibles. En archivos de más de 1 MiB, saltar a una coincidencia lejana carga una ventana con números de línea alrededor de esa coincidencia sin descargar el archivo completo.
- **Artefactos:** Busca en las vistas previas renderizadas y en las vistas de texto o código fuente, incluido el texto UTF-8 válido guardado en artefactos binarios. Al abrir una versión histórica desde **Global Search**, esa versión exacta permanece anclada en lugar de saltar a la última versión.
- **Terminales:** Busca en el historial de desplazamiento (scrollback) y en el búfer visible de la terminal activa sin quitar el foco del campo Find.

## Sintaxis de consulta {#query-syntax}

Las palabras simples coinciden en todas las categorías indexadas. Añada operadores para limitar la consulta:

| Operador | Ejemplo | Con qué coincide |
| --- | --- | --- |
| `"..."` | `"connection refused"` | Frase exacta |
| `-term` | `oauth -mock` | Excluye los documentos que contienen `term` |
| `type:` | `type:chat`, `type:code`, `type:artifact` | Una categoría (`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `in:` / `part:` | `in:tool_output`, `part:prompt` | Partes concretas del historial de un chat (`prompt`, `reply`, `thinking`, `plan`, `tool_call`, `tool_output`, `error`, `notification`) |
| `is:closed` | `retryDelay is:closed` | Incluye los historiales de agentes cerrados que se conservan durante el periodo de retención de 7 días |
| `is:archived` | `migration is:archived` | Incluye los espacios de trabajo y las pestañas archivados |
| `versions:all` | `design versions:all` | Busca en todas las versiones históricas de los artefactos, no solo en la última versión |
| `path:` | `path:backend/internal/` | Archivos que coinciden con esa ruta o patrón glob |
| `lang:` | `lang:go` | Archivos escritos en ese lenguaje |

Para limitar los resultados a un solo Worker, use el menú **All Workers** situado junto al selector de ámbito. Las palabras con dos puntos aislados, como `http://localhost:4327` o `std::vector`, permanecen como términos de búsqueda literales.

### Búsqueda multilingüe y de código {#multilingual-and-code-search}

LeapMux tokeniza y reduce las palabras a su raíz en nueve idiomas: inglés, alemán, español, francés, portugués, coreano, japonés, chino simplificado y chino tradicional. También divide identificadores en camelCase y snake_case, de modo que una consulta de `retry` coincide con `retryDelay` y `retry_delay`, y las consultas mixtas como `연결 retryDelay` funcionan sin sintaxis adicional.

## Gestionar los índices y la privacidad {#manage-indexes-and-privacy}

Cada Worker crea y guarda sus propios índices de búsqueda locales (`search.db` y `search-code.db`) en su directorio de datos. El Hub nunca ve sus consultas de búsqueda, sus resultados ni el contenido de los índices. Consulte [Modelo de confianza](/docs/security/trust-model/) para conocer las garantías de almacenamiento y eliminación.

Abra **Preferences → Search** para comprobar el estado de los índices, ajustar las cuotas de disco por Worker, pausar o reanudar la indexación en segundo plano, olvidar una carpeta indexada, reconstruir un índice o eliminar todos los datos locales de búsqueda en un Worker.

Puede ejecutar las mismas búsquedas y controles de índice desde la línea de comandos con `leapmux search`. Consulte los [comandos de búsqueda](/docs/reference/commands/search/).
