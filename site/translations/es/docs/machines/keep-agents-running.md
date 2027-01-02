---
title: "Qué se detiene y qué sigue en marcha"
description: "Qué ocurre con agentes, terminales y mensajes en cola al cerrar la ventana, salir, suspender el equipo o cerrar sesión, y dos formas de mantenerlos en marcha."
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

Esta página indica qué acciones detienen sus agentes y terminales, qué se recupera después y cómo mantenerlos en marcha.

Los agentes y las terminales se ejecutan en un equipo, no en la ventana que los muestra. Siguen en marcha mientras LeapMux se ejecuta en ese equipo y el equipo no está suspendido. De forma predeterminada, al cerrar la ventana de LeapMux Desktop también se cierra LeapMux. Puede [cambiar este comportamiento](#keep-agents-running-with-the-tray-icon).

## La ventana, la aplicación y el equipo {#the-window-the-app-and-the-computer}

Esta tabla se refiere a los agentes y las terminales del equipo que tiene delante. En las filas sobre LeapMux Desktop, la aplicación se ejecuta en modo Solo, que corresponde a **Solo** en su pantalla de inicio.

| Qué ocurre | Agentes y terminales | Qué puede hacer |
| --- | --- | --- |
| Usted cierra un navegador web que muestra LeapMux | Siguen en marcha | |
| Usted cierra la ventana de LeapMux Desktop | Se detienen | Active el [icono de la bandeja](#keep-agents-running-with-the-tray-icon) |
| Usted cierra la ventana con el icono de la bandeja activado | Siguen en marcha | |
| Usted sale de LeapMux Desktop o selecciona **Switch Mode…** | Se detienen | Use el [servicio en segundo plano](#keep-agents-running-with-leapmux-up) |
| El equipo se suspende | Se pausan hasta que el equipo se reactive | [Evite que el equipo se suspenda](#when-the-computer-sleeps) |
| El equipo pierde la conexión de red | Siguen en marcha, pero un agente no puede acceder a su modelo | Vuelva a enviar su mensaje cuando se restablezca la red |
| Usted cierra la sesión del equipo | Se detienen | Use el servicio en segundo plano con la opción de arranque con el sistema |
| Usted reinicia el equipo | Se detienen | Configure el inicio automático del servicio o de la aplicación |
| Usted actualiza LeapMux | Se detienen, porque LeapMux se reinicia | Actualice cuando ningún agente esté trabajando |

Si un agente o un comando está trabajando, o si un [chat paralelo](/docs/agents/side-chats/) todavía está respondiendo, LeapMux Desktop pregunta antes de cerrarse. El cuadro de diálogo enumera las pestañas con trabajo en curso y los chats paralelos, y **Quit Anyway** los detiene.

Los agentes de [otra máquina](#agents-on-another-machine) no se detienen cuando usted sale de LeapMux, cierra la sesión de este equipo o lo reinicia.

## Acciones en LeapMux {#actions-in-leapmux}

| Acción | Qué se detiene | Cómo continuar |
| --- | --- | --- |
| **Interrupt** | El turno en curso. La cola del agente se pausa. | Haga clic en **Resume**, encima del composer |
| **Pause Queue** | Nada. Los mensajes nuevos esperan. | Haga clic en **Resume Queue** |
| Cambiar a otra pestaña o a otro espacio de trabajo | Nada | |
| Cerrar una pestaña de agente | El agente | Seleccione **Reopen Closed Tab** en el menú de una pestaña |
| Cerrar una pestaña de terminal | El shell y sus comandos | Al volver a abrir la pestaña, se inicia un shell nuevo |
| Archivar un espacio de trabajo | Todos sus agentes y terminales | Desarchívelo, y sus agentes se inician de nuevo |
| Eliminar un espacio de trabajo | Todos sus agentes y terminales, de forma definitiva. Los archivos permanecen en el disco. | Esta acción no se puede deshacer |
| **Restart Worker…** | Todo lo que se ejecuta en esa máquina | Los agentes se inician de nuevo automáticamente |
| **Stop Worker…** | Todo lo que se ejecuta en esa máquina | [Vuelva a iniciar el Worker](/docs/machines/workers/#stop-or-restart-a-machine) |

Si la máquina está sin conexión cuando usted cierra una pestaña, o archiva o elimina un espacio de trabajo, los agentes y las terminales afectados se detienen cuando la máquina vuelve a conectarse.

Al cerrar una pestaña, LeapMux también puede preguntar qué hacer con su worktree. Consulte [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/).

## Qué se recupera después de que LeapMux se detenga {#what-comes-back-after-a-stop}

Cuando LeapMux vuelve a iniciarse, restaura su trabajo:

- **Espacios de trabajo y disposición:** Vuelven todos los espacios de trabajo, todas las pestañas y todas las divisiones.
- **Agentes:** Cada agente se inicia de nuevo y continúa la misma conversación.
- **Un turno que quedó a medias:** LeapMux no lo repite y pausa la cola de ese agente. Haga clic en **Resume**, encima del composer, y envíe un mensaje como “Continúe donde se detuvo”.
- **Mensajes en cola:** Permanecen en la cola del agente. Una cola que usted pausó sigue en pausa.
- **Terminales:** La pestaña muestra su última pantalla. Presione `Enter` para iniciar un shell nuevo. LeapMux no vuelve a ejecutar el comando anterior.
- **Pestañas de navegador:** La pestaña vuelve a abrir su última dirección cuando usted la usa. Sus demás páginas y las sesiones iniciadas se pierden. Ocurre lo mismo cuando nadie usa una pestaña de navegador en esa máquina durante 15 minutos. Consulte [Pestañas de navegador](/docs/workspace/browser/).
- **Automatizaciones:** Las programaciones y comprobaciones se reanudan en el Worker cuando vuelve a iniciarse. El ajuste **Missed** de la automatización decide si una programación omitida inicia una ejecución. Consulte [Automatizaciones](/docs/automations/).
- **Archivos:** Cuando LeapMux se detiene, no cambia ningún archivo. El trabajo de un agente permanece en su carpeta o worktree.

LeapMux no inicia un agente cuyo último inicio falló. La pestaña del agente muestra el error. Consulte [Reiniciar, reanudar y bifurcar](/docs/agents/restart-and-fork/).

## Mantener los agentes en marcha con el icono de la bandeja {#keep-agents-running-with-the-tray-icon}

Use esta opción si trabaja en LeapMux Desktop y quiere cerrar su ventana.

1. Abra **Preferences → Desktop**.
2. Active **Menu bar icon** en macOS o **Tray icon** en Windows y Linux.
3. Compruebe que **When you close the window** tiene el valor **Hide to the menu bar** o **Hide to the tray**. Este es el valor predeterminado.
4. Cierre la ventana. El icono de LeapMux permanece en la barra de menús o en la bandeja, y sus agentes siguen en marcha.

Para volver a abrir la ventana, abra el menú del icono y seleccione **Show LeapMux**. En Windows, un clic en el icono también abre la ventana. En el mismo menú, **Quit LeapMux** detiene sus agentes.

Para que LeapMux se inicie cuando usted inicie sesión en el equipo, active también **Start at login**.

En Linux, el icono de la bandeja necesita la biblioteca `libayatana-appindicator3`. Sin ella, al cerrar la ventana se sigue cerrando LeapMux.

## Mantener los agentes en marcha con `leapmux up` {#keep-agents-running-with-leapmux-up}

Use esta opción cuando los agentes deban ejecutarse sin una aplicación abierta, por ejemplo, si trabaja en un navegador web, en un teléfono o en la línea de comandos. `leapmux up` ejecuta LeapMux como servicio en segundo plano de su sistema operativo. Necesita el comando `leapmux`. Consulte [Instalar LeapMux](/docs/getting-started/installation/).

1. Salga de LeapMux Desktop. La aplicación en modo Solo y el servicio usan los mismos datos, por lo que solo uno de los dos puede ejecutarse a la vez. Si la aplicación está abierta, `leapmux up` falla con “the data directory is in use by another instance”.
2. Inicie el servicio:

   ```bash
   leapmux up
   ```

3. Elija cuándo se inicia LeapMux:
   - `1` inicia LeapMux cuando usted inicia sesión en el equipo. Se detiene cuando cierra esa sesión.
   - `2` inicia LeapMux con el equipo. Sigue en marcha aunque nadie haya iniciado sesión. En macOS y Linux, LeapMux le pide su contraseña de `sudo`. En una máquina Linux sin escritorio gráfico, funciona solo esta opción.
4. Escriba `y` para aplicar la configuración. En Windows, LeapMux también le pide la contraseña de su cuenta de Windows.
5. Abra `http://127.0.0.1:4327` en un navegador web. En la primera visita, establezca una contraseña para la cuenta `solo`. Verá los mismos espacios de trabajo que en la aplicación.

Para usar LeapMux Desktop con este servicio, abra la aplicación. Es posible que primero muestre un error, porque intenta iniciar LeapMux por su cuenta. En la pantalla de inicio, seleccione **Distributed**, escriba `http://127.0.0.1:4327` y haga clic en **Connect**. Después, haga clic en **Sign In with Your Browser** e inicie sesión como `solo`. A partir de entonces, puede salir de la aplicación en cualquier momento, y los agentes siguen en marcha.

Para volver a usar solo la aplicación, ejecute estos comandos. Después, abra la aplicación y seleccione **Solo** en la pantalla de inicio.

```bash
leapmux down
leapmux daemon solo disable
```

El servicio no vuelve a iniciarse automáticamente después de un cierre inesperado. La página [Ejecutar como servicio](/docs/self-hosting/services/) explica en detalle el estado, los logs y el arranque.

## Cuando el equipo se suspende {#when-the-computer-sleeps}

Un equipo suspendido pausa sus agentes y comandos. Continúan cuando el equipo se reactiva. Un turno puede terminar con un error, porque la conexión con el modelo se interrumpió durante la suspensión. En ese caso, vuelva a enviar su mensaje.

LeapMux evita que el equipo se suspenda en estos casos:

- **Un agente está trabajando:** durante un turno y mientras se ejecuta un subagente o un comando en segundo plano del agente. Esto también se aplica a una compilación larga que no muestra nada.
- **Una terminal está activa:** mientras un programa escribe algo en ella o mientras usted escribe.
- **Alguien usa el escritorio del equipo:** mientras aparece en la pantalla de un observador en una [pestaña de Computer](/docs/workspace/computer/), mientras usted lo graba o mientras un agente actúa en él.

Aproximadamente un minuto después del final de este trabajo, el equipo puede volver a suspenderse.

{{< callout type="info" >}}
LeapMux no impone ningún límite de tiempo. Un comando en segundo plano que nunca termina, como un servidor de desarrollo, evita que el equipo se suspenda hasta que el comando se detenga. Lo mismo ocurre con un turno que se queda bloqueado. Deténgalos antes de dejar desatendido un equipo portátil que funciona con batería.
{{< /callout >}}

El equipo puede suspenderse de todos modos en estos casos:

- Usted cierra la tapa o suspende el equipo.
- Un agente espera su respuesta. Mientras un subagente espera, el equipo también puede suspenderse entre los mensajes de los demás subagentes.
- Hay un mensaje programado o un reintento automático pendiente.
- Lo único activo es un [chat paralelo](/docs/agents/side-chats/) que responde a una pregunta.
- Un comando en una terminal no escribe nada durante un minuto.
- El equipo ejecuta Linux sin systemd o con el escritorio GNOME. GNOME decide por sí mismo sobre la suspensión.
- Un equipo portátil con Windows funciona con batería. En ese caso, muchos equipos portátiles se suspenden poco después del tiempo que indican los ajustes de energía, aunque un agente esté trabajando.

Si el trabajo debe continuar en uno de estos casos, cambie los ajustes de energía del equipo o ejecute los agentes en una máquina que no se suspenda.

## Agentes en otra máquina {#agents-on-another-machine}

Un agente en otra máquina no depende del equipo que usted usa.

| Cómo se conecta la máquina | Cuando su equipo se suspende o LeapMux se cierra |
| --- | --- |
| [Por SSH](/docs/machines/ssh-hosts/) | Sus agentes siguen en marcha. Puede volver a acceder a ellos cuando su equipo se conecte de nuevo. |
| [Con su propia conexión a un Hub](/docs/machines/outbound-worker/) | Sus agentes siguen en marcha. Si el Hub está en un servidor, puede seguir accediendo a ellos desde cualquier otro dispositivo. |

## Páginas relacionadas {#related}

- [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/): vea cómo avanzan sus agentes mientras trabajan.
- [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/): qué ocurre con un mensaje que espera.
- [Solución de problemas](/docs/troubleshooting/): un agente o una pestaña no volvió a aparecer.
