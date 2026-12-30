---
title: "Sus máquinas (Workers)"
description: "Lea la lista Workers: vea qué máquina está en línea, vuelva a conectarla, deténgala, reiníciela o actualícela, y compruebe una máquina cuya clave cambió."
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

Esta página explica la sección **Workers** de la barra lateral izquierda. Muestra las máquinas que ejecutan sus agentes, y desde ella puede controlar cada máquina.

Un Worker es el componente de LeapMux que se ejecuta en una máquina e inicia en ella los agentes, las terminales y las pestañas de navegador. En modo Solo, LeapMux inicia uno automáticamente en su propio equipo. Cada máquina que añade tiene su propia fila.

## Leer la lista {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="La sección Workers con cuatro máquinas: ml-train con un icono azul de CPU y un distintivo SSH, gpu-devbox con un icono naranja de Linux, Local con un icono verde azulado de macOS (cada una con un punto verde) y staging-box con un punto ámbar, el texto Unknown host key y el botón Verify Key" caption="Cada fila es una máquina. Su icono coloreado la identifica en toda la aplicación, y el punto muestra su estado." >}}

- **Punto verde:** La máquina está en línea.
- **Punto rojo:** La máquina está sin conexión. Sus pestañas muestran su último contenido, y usted no puede usarlas.
- **Punto ámbar:** La máquina requiere su atención. La línea situada debajo del nombre indica el motivo.
- **Distintivo SSH:** LeapMux se conecta a esta máquina [por SSH](/docs/machines/ssh-hosts/).

Cada máquina recibe un icono correspondiente a su sistema operativo (Linux, macOS o Windows) y un color de la paleta del tema activo cuando se registra o se inicia por primera vez. Cuando tiene más de una máquina, LeapMux muestra el icono coloreado de la máquina en los checkouts, las carpetas y las pestañas para que pueda identificar a qué máquina pertenece cada elemento. En la fila de un espacio de trabajo con una sola ubicación, el icono aparece delante del título. Las pestañas situadas dentro de un checkout o una carpeta omiten el icono repetido de la máquina, salvo cuando una pestaña hija se ejecuta en una máquina diferente.

Haga clic en una fila para ver los [túneles](/docs/machines/tunnels/) hacia esa máquina. Abra su menú `⋯`, o haga clic en la fila con el botón derecho, para ver su versión, su sistema operativo y todas las acciones, incluidas **Check Agents…** (que abre **Preferences → Agents** con esa máquina desplegada) y **Automation Runs…** (que define cuántas [ejecuciones de automatizaciones](/docs/automations/runs/#cleanup-of-old-runs) terminadas se conservan en esa máquina). Haga doble clic en el nombre para cambiarlo.

### Cambiar el icono y el color de una máquina {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="El cuadro de diálogo Customize Worker para gpu-devbox con una vista previa en vivo que incluye una fila de checkout de ejemplo, trece muestras de color del tema con el naranja seleccionado, el botón Random, pestañas de categorías de iconos, un cuadro de búsqueda y una cuadrícula de iconos" caption="Elija un color del tema y un icono para una máquina." >}}

1. Haga clic en el icono de la máquina en **Workers**, o abra su menú `⋯` y seleccione **Change Icon & Color…**.
2. Seleccione un color de la paleta del tema o haga clic en **Random** para obtener otro color.
3. Seleccione un icono y haga clic en **Save**. **OS & Devices** incluye distribuciones de Linux como Ubuntu, Debian y Fedora. **Server & Cloud** incluye plataformas como Docker y Kubernetes. El cuadro de búsqueda permite buscar en todas las categorías, incluida la colección completa de Lucide.

La elección se guarda en la máquina y se adapta automáticamente cuando cambia de tema. También puede pasar `--icon` y `--icon-color` a `leapmux daemon worker register`. Por ejemplo, use `--icon os:ubuntu`, `--icon platform:docker` o `--icon lucide:rocket`.

Cuando inicia un agente, una terminal o una pestaña de navegador, la máquina se selecciona en el menú **Worker** del lanzador.

## Añadir una máquina {#add-a-machine}

| Su situación | Qué hacer |
| --- | --- |
| Puede acceder a la máquina con `ssh` | Haga clic en `>_` en el encabezado de la sección. Consulte [Añadir una máquina por SSH](/docs/machines/ssh-hosts/). |
| No puede acceder a ella con `ssh`, ejecuta Windows o debe seguir accesible cuando su equipo está apagado | Haga clic en **+** en el encabezado de la sección. Consulte [Añadir una máquina sin acceso SSH](/docs/machines/outbound-worker/). |
| Es este equipo, y LeapMux Desktop está conectado a un Hub en otra máquina | Active **Preferences → Desktop → Run local Worker on this device** |

El Worker local de la última fila se ejecuta mientras LeapMux Desktop está abierto y usted tiene la sesión iniciada. Sus agentes se detienen cuando usted cierra la sesión, selecciona **Switch Mode…** o sale de la aplicación.

## Cuando una máquina está sin conexión {#when-a-machine-is-offline}

Un Worker vuelve a conectarse automáticamente. Espera más tiempo después de cada fallo, pero nunca más de unos cuatro minutos. No reinicie el Worker para acelerar este proceso, porque un reinicio finaliza sus agentes y shells.

La línea situada debajo del nombre indica cuál es el problema:

| Texto | Significado | Botón |
| --- | --- | --- |
| **Worker offline** | La máquina no tiene conexión con el Hub | **Refresh Status** vuelve a leer el estado |
| **Connection interrupted** | La máquina está en línea, pero esta ventana perdió su conexión con ella | **Retry Connection** establece la conexión de inmediato |
| **Reconnecting…** | El Worker local de este equipo espera su siguiente intento | **Reconnect** establece la conexión de inmediato |
| **Local Worker failed** | El Worker local de este equipo no se inició | **Retry Local Worker** vuelve a iniciarlo |
| **SSH disconnected** o **Sign-in required** | LeapMux perdió la conexión SSH | Consulte [Volver a conectar](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | El equipo que ejecuta `ssh` no conoce la clave de esta máquina SSH | **Verify Key** muestra la clave, para que pueda [compararla](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | La máquina SSH muestra una clave distinta de la anterior | **Verify Key** muestra la clave nueva y [los pasos](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

Si la línea indica que un gateway está sin conexión, inicie la máquina que aparece en ella. Esa máquina establece la [conexión SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) con esta.

Si una máquina sigue sin conexión, compruebe que está encendida, que no está suspendida y que está conectada a la red. Después, ejecute en ella `leapmux daemon worker status`. Para otras causas, consulte [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/).

## Detener o reiniciar una máquina {#stop-or-restart-a-machine}

Tanto una detención como un reinicio finalizan todos los agentes, shells, pestañas de navegador y túneles de esa máquina, en todos los espacios de trabajo. La máquina permanece registrada, y LeapMux conserva las conversaciones y la última pantalla de cada terminal. Si esta máquina conecta otras máquinas por SSH, esas conexiones también finalizan, pero los agentes de esas máquinas siguen en marcha.

1. Abra el menú de la máquina y seleccione **Restart Worker…** o **Stop Worker…**.
2. Abra **View Affected Tabs** y compruebe que no se está ejecutando nada importante.
3. Haga clic en **Restart Worker** o **Stop Worker**. Cuando hay trabajo en curso, el botón de reinicio muestra **Stop Work and Restart**. Si espera más de 60 segundos, haga clic primero en **Check Again**, porque la lista puede estar desactualizada.

Después de un reinicio, los agentes se inician de nuevo automáticamente y conservan sus conversaciones. Un turno que el reinicio interrumpió no continúa. Consulte [Qué se recupera después de que LeapMux se detenga](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop).

Después de una detención, la forma de volver a iniciarlo depende de cómo se ejecuta el Worker:

| Cómo se ejecuta el Worker | Cómo volver a iniciarlo |
| --- | --- |
| Servicio en segundo plano | Ejecute `leapmux daemon worker start` en la máquina. También se inicia con el siguiente inicio de sesión o arranque de la máquina. |
| Por SSH | Seleccione **Connect SSH** o **Reconnect SSH** en el menú de la máquina |
| Worker local de LeapMux Desktop | Vuelva a activar **Run local Worker on this device** |
| En una terminal con `leapmux daemon worker run` | Vuelva a ejecutar el comando |

LeapMux desactiva las acciones que no funcionan con una máquina:

- **Su propio equipo en modo Solo:** El Worker forma parte del propio LeapMux. Salga de LeapMux Desktop y vuelva a abrirlo, o ejecute `leapmux daemon solo restart`.
- **Worker local de LeapMux Desktop:** Puede detenerlo solo en ese equipo. Para reiniciarlo, reinicie la aplicación.
- **Contenedor:** Puede reiniciar el Worker, pero solo su herramienta de contenedores puede detenerlo.
- **Una máquina sin conexión o un Worker que se ejecuta con permisos de administrador:** Use los comandos en la propia máquina.

Si el cuadro de diálogo muestra **Restart unconfirmed** o **Stop unconfirmed**, LeapMux perdió la conexión antes de ver el resultado. Compruebe la máquina antes de volver a intentarlo.

**Restart Hermes Gateway…**, en el mismo menú, controla un servicio distinto. Consulte [Reiniciar el gateway de Hermes](/docs/agents/hermes-gateway/).

## Cuando una máquina tiene otra versión {#when-a-machine-has-another-version}

Se recomienda que una máquina ejecute la misma versión de LeapMux que el Hub. Con otra versión, algunas pestañas no pueden volver a abrirse. La línea situada debajo del nombre muestra uno de estos textos:

- **Update available:** LeapMux puede actualizar esta máquina SSH por usted. Haga clic en **Update**. Consulte [Actualizar LeapMux en la máquina](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine).
- **Newer than Hub** o **Build mismatch:** Haga clic en **Details** para comparar las versiones y copiar el comando.

En el caso de un servicio en segundo plano, instale en la máquina la versión del Hub y reinicie allí el Worker. Esto finaliza sus agentes y shells. La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) contiene los pasos, también para un contenedor.

## Cuando cambia la clave de una máquina {#when-the-key-of-a-machine-changed}

Cada Worker tiene una clave que demuestra su identidad. LeapMux recuerda la clave desde la primera conexión. Si más adelante la clave es diferente, LeapMux no envía nada a la máquina y abre **Worker public key changed**.

Esto es poco frecuente. Un Worker conserva su clave, y una máquina que usted registra de nuevo cuenta como una máquina nueva, sin esta advertencia. Una clave diferente puede significar que otro programa se hace pasar por su máquina. Compruebe la clave antes de aceptarla.

{{< screenshot src="worker-key-mismatch" alt="El cuadro de diálogo Worker public key changed con el valor SHA-256 y la clave pública completa, tanto los esperados como los anunciados, y los botones Reject y Accept" caption="Compare el valor Announced con el valor que muestra la propia máquina." >}}

1. Copie el valor **SHA-256** que aparece en **Announced** y haga clic en **Reject**.
2. Abra un shell en la máquina sin usar LeapMux, por ejemplo, con `ssh`.
3. Muestre el estado del Worker:

   ```bash
   leapmux daemon worker status
   ```

4. Compare la línea `Key SHA-256` con el valor que copió.
5. Si los valores son iguales, abra el menú de la máquina en **Workers** y seleccione **Verify Worker Key…**. En el cuadro de diálogo, haga clic en **Accept** y vuelva a hacer clic en el botón para confirmar.
6. Si los valores son diferentes, no acepte la clave. Informe a la persona que administra el Hub.

El comando del paso 3 es diferente para estas máquinas:

- **Un equipo con LeapMux Desktop en modo Solo o con `leapmux up`:** `leapmux daemon solo status`
- **Un Worker en un contenedor:** `docker exec <container> leapmux daemon worker status`
- **Una máquina a la que LeapMux se conecta por SSH:** El valor es `key_sha256`, en la última línea de esta salida:

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### Cuando un comando rechaza la clave {#when-a-command-refuses-the-key}

El comando `leapmux` recuerda las claves por separado de la aplicación. Cuando rechaza una clave, muestra el valor nuevo después de `presented`. Compare ese valor del mismo modo. Si es correcto, elimine la clave antigua en el equipo donde falló el comando:

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

Si el comando usó `--hub`, indique aquí el mismo `--hub`. La siguiente conexión guarda la clave nueva.

Un Worker también recuerda las claves de los demás Workers de usted. Las necesita para enviar los cambios de los títulos de sus espacios de trabajo y de la memoria compartida, y para un túnel que se inicia en una pestaña. Mientras la clave de una máquina sea distinta de la guardada, esa máquina no recibe ningún cambio, y **Preferences → Memory** lo indica. Después de comprobar la clave nueva, elimine la guardada. Hágalo en la máquina que rechaza la clave nueva:

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

Para ver el valor SHA-256 de cada clave en la que confía esta aplicación o este navegador, abra **Preferences → Advanced → Trusted Worker keys**.

## Eliminar una máquina {#remove-a-machine}

En el menú, **Deregister…** finaliza todo lo que se ejecuta en la máquina y elimina la máquina de LeapMux. Para una máquina SSH, el menú incluye en su lugar [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove). Para volver a usar la máquina, añádala de nuevo. La página [Administrar los Workers](/docs/self-hosting/managing-workers/#remove-a-worker) explica qué permanece en el disco de la máquina.

Si es su única máquina, pierde también [los títulos de sus espacios de trabajo y la memoria compartida](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). En ese caso, el cuadro de diálogo le pide que lo acepte.

## Páginas relacionadas {#related}

- [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/): qué efecto tiene cada acción en sus agentes.
- [Acceder a un servicio de otra máquina](/docs/machines/tunnels/): los túneles de esta lista.
- [Modelo de confianza](/docs/security/trust-model/): por qué LeapMux recuerda las claves y qué puede ver un Hub.
