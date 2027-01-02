---
title: "Configurar Computer Use"
description: "Instale la aplicación complementaria, conceda los permisos y active Computer Use para que usted y sus agentes abran el escritorio de un Worker en una pestaña."
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

Esta página explica cómo preparar la máquina de un Worker para las [pestañas de Computer](/docs/workspace/computer/). Hágalo una sola vez en cada máquina que ejecute un Worker.

Computer Use está desactivado de forma predeterminada en todos los Workers. Puede activarlo solo mediante un comando en la máquina del Worker o un cambio en LeapMux Desktop.

## Qué necesita {#what-you-need}

Computer Use necesita un segundo programa en la máquina del Worker, **LeapMux Computer Use**. Esta aplicación complementaria captura la pantalla y envía las entradas al escritorio. Se incluye tanto en la descarga de la aplicación de escritorio como en la del comando. La imagen de contenedor no la incluye.

- **macOS:** Necesita macOS 14 o posterior y [dos permisos](/docs/getting-started/operating-system-permissions/#computer-use) para LeapMux Computer Use.
- **Windows:** Ejecute el Worker en la sesión de escritorio del usuario que inició sesión. Si ejecuta el Worker en segundo plano, use el [arranque al iniciar sesión](/docs/getting-started/operating-system-permissions/#windows).
- **Linux:** Para un escritorio aislado, instale `sway` o `Xvfb`. Para el escritorio del usuario que inició sesión, necesita una sesión de X11 y Pango con Cairo para dibujar el indicador de control. Para detectar el [atajo de detención](/docs/getting-started/operating-system-permissions/#linux), LeapMux necesita permiso para leer las pulsaciones de un teclado. LeapMux Computer Use necesita la versión 2.39 o posterior de glibc, como en Ubuntu 24.04 y Debian 13.

LeapMux nunca instala un servicio con más privilegios ni cambia a la sesión de otro usuario.

Un Worker que LeapMux inicia por SSH recibe solo el programa `leapmux`. Para usar Computer Use en un Mac sin LeapMux Desktop, instale el [paquete completo del comando](/docs/getting-started/installation/#install-the-leapmux-command) y ejecute el Worker de ese paquete. En Linux, instale el paquete en esa máquina y ejecute el siguiente comando.

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### Permisos para macOS {#permissions-for-macos}

Para **LeapMux Computer Use**, siga [los pasos para macOS](/docs/getting-started/operating-system-permissions/#computer-use). Después, mientras el Worker esté en marcha, ejecute `leapmux daemon worker computer check`.

### Programas para Linux {#programs-for-linux}

Cada uno de estos programas añade una función. El resto de la pestaña de Computer también funciona sin él.

| Programa | Escritorio | Función |
| --- | --- | --- |
| `wmctrl` | X11 y `Xvfb` | Mueve, cambia de tamaño, enfoca y cierra ventanas |
| `xclip` | X11 y `Xvfb` | Usa el portapapeles |
| `parec` | X11 | Reproduce el sonido del escritorio |
| `wl-copy`, `wl-paste` | `sway` | Usa el portapapeles |
| `Xwayland` | `sway` | Ejecuta aplicaciones de X11 |
| `gtk-launch` | Todos los escritorios | Abre una aplicación instalada |
| `dbus-daemon` y el paquete `at-spi2-core` | `sway` y `Xvfb` | Lee los botones y los campos de las aplicaciones |

Un snap no se inicia en un escritorio virtual. En Ubuntu, Firefox y Chromium son snaps, así que instale otro paquete de navegador para un escritorio virtual, como Google Chrome.

En un escritorio físico, inicie las aplicaciones Qt con la variable `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`. Sin ella, los agentes pueden leer los botones y los campos de estas aplicaciones solo mientras se ejecuta un lector de pantalla.

## Activar Computer Use {#turn-computer-use-on}

Computer Use tiene dos modos. En el modo `observe`, usted y sus agentes pueden ver el escritorio, hacer capturas de pantalla y leer su texto. En el modo `control`, usted y sus agentes también pueden usar el mouse y el teclado.

{{< callout type="warning" >}}
**El modo `control` entrega el escritorio a sus agentes.** Un agente que tiene el control puede usar todas las aplicaciones abiertas con las sesiones que usted inició en ellas. También puede responder a las solicitudes de contraseña y de administrador del sistema. Cuando conoce la contraseña de usted, puede desbloquear la pantalla. Habilite este modo solo en una máquina en la que lo acepte.
{{< /callout >}}

En el lanzador o en la pestaña de Computer, revise el comando y haga clic en **Run in Terminal** para ejecutarlo en este Worker, o haga clic en **Copy** para ejecutarlo usted mismo. La terminal se abre en una ventana flotante junto a la página y la página repite la comprobación automáticamente cuando termina el comando. En un teléfono, la terminal se abre en el mismo tile.

Para elegir un modo en un shell de la máquina del Worker, ejecute uno de estos comandos.

```bash
# Ver y controlar el escritorio
leapmux daemon worker computer enable --mode control

# O solo verlo, hacer capturas de pantalla y leer su texto
leapmux daemon worker computer enable --mode observe
```

El comando modifica la política del Worker que se ejecuta en esta máquina y muestra el directorio de datos de ese Worker. Si se ejecuta más de un Worker, el comando no cambia nada y los enumera. Vuelva a ejecutarlo con el `--data-dir` del Worker que desea modificar.

Añada `--data-dir` a cada comando `leapmux daemon worker computer` de esta página, para un Worker detenido que tiene su propio directorio de datos o para un Worker que se ejecuta con otro `XDG_STATE_HOME`. Sin esa opción, el comando puede modificar otro Worker.

Compruebe la política, la aplicación complementaria y lo que falta:

```bash
leapmux daemon worker computer check
```

Si el Worker está en ejecución, este comando muestra lo que indica el Worker. De lo contrario, muestra lo que encontraría un Worker que se iniciara desde este shell. Un Worker que se inicia de otra manera puede tener otro resultado.

Compruebe los permisos y los codificadores de video de sus Workers conectados, desde cualquier máquina:

```bash
leapmux doctor --computer
```

Ya puede [abrir una pestaña de Computer](/docs/workspace/computer/#open-a-computer-tab). Si todavía falta algo, la pestaña lo muestra:

{{< screenshot src="computer-setup-card" alt="Tarjeta macOS Computer Use setup en una pestaña de Computer. LeapMux Computer Use está instalado y en ejecución, y tiene el permiso para grabar la pantalla. El permiso para controlar todas las aplicaciones tiene una cruz, y el texto de debajo indica los pasos." caption="Corrija el problema de cada línea que tiene una cruz y haga clic en Check Again." >}}

## Desactivar Computer Use {#turn-computer-use-off}

Este comando desactiva Computer Use en todos los Workers que encuentra en esta máquina y termina las sesiones de inmediato:

```bash
leapmux daemon worker computer disable
```

Con `--data-dir`, modifica solo el Worker indicado.

En macOS, al desactivar Computer Use se conserva la copia de LeapMux Computer Use en el directorio de datos del Worker. También se conservan los permisos en Ajustes del Sistema (System Settings). Desactívelos allí para revocar el acceso.

Cuando un Worker no acepta el cambio, o cuando el comando no puede determinar qué Workers están en ejecución, el comando modifica igualmente los demás Workers. A continuación, muestra cada problema y termina con el código `1`. En ese caso, Computer Use puede seguir activado. Reinicie el Worker que falló. Para un Worker que no aparece en la salida del comando, vuelva a ejecutar el comando con el `--data-dir` de ese Worker.

## Video en un Worker de Linux {#video-on-a-linux-worker}

LeapMux usa el codificador por hardware de la máquina (VA-API o NVENC). Cuando la máquina no tiene ninguno, el Worker descarga una versión fijada de la biblioteca OpenH264 de Cisco. Para seguir usando JPEG en su lugar, prohíba la descarga:

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

Para volver a permitir la descarga, use `--allow-openh264-download=true`. Sin `--mode`, el comando mantiene el modo que usted eligió antes.

## Páginas relacionadas {#related}

- [Pestañas de Computer](/docs/workspace/computer/): abra el escritorio, comparta el control y grabe.
- [Sus máquinas (Workers)](/docs/machines/workers/): añada otra máquina.
