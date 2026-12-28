---
title: "Uso y límites"
description: "Consulte cuánto queda de sus suscripciones de agentes, cuántos tokens usaron sus agentes y cuánto costaron a precios de API, en todas sus máquinas a la vez."
type: docs
weight: 7
source_blob: 8171f6c98a1a698fa588d81eae0e2d5b88e52291
---

La vista **Usage** responde a dos preguntas: cuánto queda de los límites de su suscripción y cuántos tokens usaron sus agentes. Abarca todos los agentes de todas las máquinas conectadas a LeapMux.

Presione `⌘U` / `Ctrl+U` para abrirla como una pestaña. La pestaña tiene tres modos: **Overview**, **Limits** y **Sessions**.

{{< video-clip src="usage-dashboard" alt="La pestaña Usage: el usuario oculta Cache read en el gráfico diario, cambia a Limits para ver las ventanas de cuota y los saldos de créditos, despliega una sesión en Sessions para ver sus turnos y abre el resumen Usage Limits desde la barra lateral" caption="Overview muestra lo que usó, Limits muestra lo que queda y Sessions muestra cada conversación." >}}

## Consultar cuánto queda {#see-how-much-is-left}

La sección **Usage** de la barra lateral izquierda siempre muestra los límites que alcanzará primero. Haga clic en ella para abrir el resumen **Usage Limits**. Haga clic en **Refresh Limits** junto al encabezado de la sección para actualizar los límites sin abrir el resumen. Cuando la barra lateral está contraída, el botón con el gráfico muestra el porcentaje más alto.

{{< screenshot src="usage-quick-popover" alt="El resumen Usage Limits encima de la sección Usage de la barra lateral: tres cuentas con sus porcentajes y sus horas de restablecimiento, un saldo de créditos y tres agentes que usan tokens en este momento" caption="El resumen muestra cada cuenta, la hora de su restablecimiento y los agentes que usan tokens en este momento." >}}

Para ver más detalles, haga clic en **Open Usage Tab**, o seleccione **Limits** en la pestaña. Allí verá estas partes:

- **Rolling quota windows:** Una tarjeta para cada cuenta, con cada límite del plan, como una ventana de 5 horas y una ventana de 7 días. LeapMux contabiliza cada cuenta una sola vez, aunque la usen varias máquinas. Cuando usa dos o más cuentas con un mismo agente, una tarjeta adicional muestra su uso combinado. La marca **Overage** significa que usa más de lo que incluye el plan, lo que puede tener un costo adicional.
- **Credit, budget & prepaid balances:** Los créditos y el dinero prepagado, en la unidad del proveedor.
- **Pay-as-you-go agents:** Lo que gastó con un agente que no tiene un límite de plan.
- **Burning now & waiting for reset:** Los agentes que usan tokens en este momento, y los agentes que esperan hasta que se restablezca un límite. **Focus Tab** abre la pestaña, **Interrupt** detiene el turno y **Cancel Retry** elimina un reintento programado.

{{< screenshot src="usage-limits" alt="La pestaña Usage en el modo Limits: tarjetas de una cuenta de Claude Code, una de Codex y una de OpenCode con sus ventanas de 5 horas y de 7 días, y un saldo de créditos de Codex" caption="La marca fina de cada barra muestra el ritmo uniforme. Una barra que sobrepasa la marca consume el límite demasiado rápido." >}}

Use los filtros de agentes y Workers para elegir qué límites mostrar. Puede seleccionar varias entradas en cada menú. Por ejemplo, seleccione Claude Code y Codex y, a continuación, tres Workers para ver esos dos agentes en esas máquinas. Seleccione la primera entrada de un menú para quitar el filtro correspondiente.

Haga clic en **Refresh Usage** junto al encabezado de la pestaña para actualizar los datos de los agentes y Workers seleccionados.

La marca fina de una barra muestra cuánto habría usado hasta ahora a un ritmo uniforme. La línea situada debajo de la barra indica el resultado: **Lasts to reset** (dura hasta el restablecimiento), o el tiempo que falta para que alcance el límite. El botón **Pace** determina si LeapMux cuenta cinco días laborables o los siete días de la semana.

LeapMux muestra un límite solo cuando el agente o su proveedor lo indica. Un agente que usted usa con una clave de API no tiene un límite de plan.

El lanzador también muestra el porcentaje en su lista de agentes, para que pueda elegir otro agente antes de alcanzar un límite. Cuando el agente seleccionado está cerca de un límite, o lo alcanzará antes del restablecimiento, el lanzador muestra ese límite también encima del campo de mensaje. Por ejemplo, `Claude Code 74% 5h · ~1h 9m` significa que ya se usó el 74 % de la ventana de 5 horas, y que a este ritmo alcanzará el límite en aproximadamente 1 hora y 9 minutos.

## Consultar lo que usó {#see-what-you-used}

Seleccione **Overview**. Al principio muestra los últimos 30 días. Cambie el período con **Today**, **7d**, **30d** o **Custom…**, y alterne entre **Tokens** y **Est. cost**.

{{< screenshot src="usage-overview" alt="La pestaña Usage en el modo Overview: los límites más próximos, el total de tokens con una lista de agentes y un gráfico con una barra apilada para cada día" caption="Haga clic en un agente para ver solo ese agente. Vuelva a hacer clic en el mismo agente para verlos todos." >}}

En **Overview** y **Sessions** también puede seleccionar varias cuentas, modelos o carpetas del proyecto. **Refresh Usage** mantiene los filtros. Si incluye actividad fuera de LeapMux, los Workers seleccionados leen primero los historiales locales a los que usted les ha dado acceso. A continuación, actualizan los totales.

El gráfico divide los tokens en cinco partes:

| Parte | Qué cuenta |
| --- | --- |
| **Uncached input** | Entrada que el modelo leyó por primera vez |
| **Cache read** | Entrada que el proveedor ya había almacenado en una solicitud anterior, a un precio más bajo |
| **Cache write** | Entrada que el proveedor almacenó para una solicitud posterior |
| **Output** | El texto de las respuestas |
| **Reasoning** | El razonamiento del modelo |

**Cache read** suele ser la parte más grande. Haga clic en ella debajo del gráfico para ocultarla y ver mejor las demás partes.

Debajo del gráfico aparecen **Cache hit rate** y cuatro totales más. La tabla **Breakdown** enumera los mismos tokens para cada modelo, máquina o carpeta de proyecto, y un calendario muestra las últimas ocho semanas.

## Examinar una conversación {#look-into-one-conversation}

Seleccione **Sessions** y haga clic en una sesión para ver sus turnos. Cada turno indica su modelo, sus tokens y su costo. Un subagente tiene sus propias filas debajo del turno que lo inició, y LeapMux no cuenta sus tokens dos veces.

En Antigravity CLI, **Breakdown** y el filtro de modelos agrupan todos los niveles de esfuerzo de un mismo modelo. Por ejemplo, el uso de `gemini-4-neon-high` y de `gemini-4-neon-low` se suma al total de `gemini-4-neon`. **Sessions** muestra el nivel de esfuerzo por separado cuando el agente lo indica.

Hermes guarda solo los totales de cada modelo de una sesión. Por eso, una sesión de Hermes muestra estos totales en lugar de sus turnos, y LeapMux los asigna al día de la primera solicitud.

Haga clic en **Jump** para ir a un turno en el chat, o en **Open Child** para abrir la pestaña de un subagente.

{{< screenshot src="usage-sessions" alt="La pestaña Usage en el modo Sessions con una sesión desplegada que muestra cuatro turnos con su modelo, sus tokens, su costo y un botón Jump" caption="Live tab marca una sesión con una pestaña abierta. External marca una sesión de fuera de LeapMux, o de una pestaña que usted cerró." >}}

## Incluir sesiones de fuera de LeapMux {#include-sessions-from-outside-leapmux}

LeapMux cuenta los agentes que se ejecutan en LeapMux. También puede leer los archivos de sesión de los mismos agentes cuando se ejecutan en su propia terminal, pero solo si usted lo permite.

Cuando abre la pestaña por primera vez, aparece la pregunta **Include local CLI history?** (¿incluir el historial local de la CLI?). Elija una respuesta:

- **Enable All:** Leer los archivos de todos los agentes que encontró LeapMux.
- **Choose Agents…:** Seleccionar los agentes.
- **LeapMux Only:** No leer ningún archivo.

LeapMux se limita a leer estos archivos. Para cambiar su respuesta, abra **Preferences → Usage**. Para ocultar por un momento las sesiones externas, haga clic en **Scope: All Activity**.

## Entender el costo {#understand-the-cost}

El costo es una estimación a precios de API. **No es la factura de su suscripción.** Para cada turno, LeapMux usa el primero de estos precios que exista:

1. El costo que indica el agente.
2. El precio que usted definió para el modelo.
3. La lista de precios de LeapMux. Indica el precio vigente el día del turno.

Un modelo sin precio muestra **Plan quota**. Para añadir un precio, haga clic en **Set Price** junto al modelo en la tabla **Breakdown**.

En Antigravity CLI, el precio que establezca para `gemini-4-neon` se aplica a todos los niveles de esfuerzo de ese modelo. Si establece un precio para `gemini-4-neon-high`, ese precio tiene prioridad para esa variante.

Cada máquina descarga una vez al día la lista de precios más reciente de leapmux.dev. Para descargarla ahora, haga clic en **Set Price** y luego en **Check for New Prices**. Puede [desactivar la descarga](/docs/self-hosting/configuration-reference/#model-catalog-options). En ese caso, la máquina usa los precios incluidos en su versión de LeapMux.

## Ocultar nombres y exportar los datos {#hide-names-and-export-the-data}

- **Redact PII** oculta las direcciones de correo electrónico de las cuentas, los nombres de las organizaciones y los nombres de las carpetas. Active esta opción antes de compartir su pantalla.
- **Export** guarda la vista como CSV o JSON. El archivo respeta los filtros y **Redact PII**.

Cada máquina conserva su propio historial de uso durante 92 días, y el Hub no lo recibe. Puede cambiar el número de días de cada máquina en **Preferences → Usage**. La página [Preferencias](/docs/preferences/settings/) enumera las demás opciones.

## Usar la línea de comandos {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) muestra las mismas cifras. El período predeterminado son los últimos siete días.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## Si algo sale mal {#if-something-goes-wrong}

- **Una tarjeta indica “Stale”:** Los datos tienen más de 15 minutos de antigüedad. Haga clic en **Refresh Usage**. Cada Worker espera al menos un minuto entre solicitudes manuales al mismo proveedor. El proveedor puede exigir una espera más larga.
- **Una máquina está sin conexión:** Consulte el estado de la conexión en el filtro de Workers. **Overview** incluye los totales guardados solo si coinciden el período y los filtros. Seleccione los Workers conectados para excluir los totales guardados.
- **La pestaña no se abre:** Al menos una máquina debe estar en línea para abrir una pestaña **Usage** nueva.
