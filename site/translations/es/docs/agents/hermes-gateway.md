---
title: "Reiniciar el gateway de Hermes"
description: "Reinicie el servicio en segundo plano que ejecuta sus pestañas de Hermes en LeapMux: qué se detiene, qué pasos seguir y qué significa cada resultado."
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

Esta página explica cómo reiniciar el gateway de Hermes desde LeapMux, por ejemplo para cargar una configuración modificada o una versión nueva de Hermes. LeapMux nunca reinicia el gateway automáticamente.

Hermes ejecuta sus sesiones en un único servicio en segundo plano, el gateway de Hermes. El gateway atiende sus pestañas de Hermes, y también sus chats, bots y trabajos de Hermes fuera de LeapMux. Por eso se reinicia todo el gateway, y no una sola pestaña. Cuando cierra una pestaña de Hermes, LeapMux detiene el trabajo de esa sesión, y el gateway continúa.

{{< callout type="warning" >}}
Un reinicio afecta a todos los perfiles de Hermes que atiende el gateway, también fuera de LeapMux. Puede detener chats, bots y trabajos, y es posible que sus programas tengan que volver a conectarse. En Linux, también puede detener comandos que siguen en ejecución y que proceden de gateways de Hermes ya finalizados.
{{< /callout >}}

## Antes de empezar {#before-you-begin}

LeapMux puede reiniciar el gateway cuando se cumplen todas estas condiciones:

- La máquina le pertenece a usted en LeapMux y está en línea.
- No hay ningún trabajo en ejecución en el gateway.
- El gateway se ejecuta como servicio de su cuenta de usuario: `hermes-gateway.service` en systemd en Linux, o `ai.hermes.gateway` en launchd en macOS.

En Windows, LeapMux no reinicia el gateway.

## Reiniciar el gateway {#restart-the-gateway}

1. Haga clic con el botón derecho en una pestaña de Hermes, o abra el menú de la máquina en la sección **Workers** de la barra lateral. Seleccione **Restart Hermes Gateway…**.
2. Seleccione las máquinas. Un Worker es el programa que ejecuta sus agentes en una máquina. **This Worker**, que ya está seleccionado, reinicia solo el gateway de esta máquina. **All Workers** incluye también sus demás máquinas que tienen una pestaña de Hermes conectada.
3. Lea el número de perfiles y las advertencias. Abra **View Affected Gateways** para ver cada perfil y para excluir un gateway de otra máquina.
4. Haga clic en **Restart Gateway** en un plazo de 60 segundos. Pasado ese tiempo, haga clic primero en **Check Again**.

**Ready** significa que un gateway nuevo atiende los mismos perfiles. Compruebe sus demás programas de Hermes y vuelva a conectarlos si lo necesitan. LeapMux no cambia la configuración del servicio.

## Si algo sale mal {#if-something-goes-wrong}

El cuadro de diálogo puede rechazar el reinicio antes de que empiece:

- **“Gateway is busy.”** Hay trabajo en ejecución en el gateway. Espere hasta que termine y haga clic en **Check Again**.
- **“A verified Hermes user service is required.”** El gateway no se ejecuta como servicio de su cuenta de usuario, o Hermes no usa la carpeta `~/.hermes`. En ese caso, reinicie el gateway con el comando `hermes gateway` en una terminal.
- **“Could not match this tab to the verified service.”** La pestaña no tiene conexión con este gateway. Vuelva a empezar desde el menú de la máquina en la sección **Workers**.
- **“Could not verify activity.”** LeapMux no obtuvo una respuesta utilizable sobre el gateway. Compruebe que la máquina esté en línea y que el gateway esté en ejecución. Después, haga clic en **Check Again**.

Después del reinicio, cada gateway muestra uno de estos resultados:

| Resultado | Qué hacer |
| --- | --- |
| **Ready** | El reinicio se completó correctamente. |
| **Busy** | Empezó un trabajo en el gateway después de la comprobación, por lo que LeapMux no lo reinició. Inténtelo de nuevo más tarde. |
| **Skipped** | El gateway cambió después de la comprobación, o la comprobación era demasiado antigua. Vuelva a intentar el reinicio. |
| **Refused** | LeapMux no reinició este gateway. El texto situado debajo del resultado indica el motivo. |
| **Unconfirmed** | LeapMux no conoce el resultado, porque se cortó la conexión o ningún gateway nuevo respondió a tiempo. Compruebe primero la máquina, porque el reinicio todavía puede producirse. |
| **Not attempted** | LeapMux se detuvo después de un resultado sin confirmar, o la comprobación era demasiado antigua. Vuelva a intentar el reinicio para este gateway. |

## Páginas relacionadas {#related}

- [Hermes en LeapMux](/agents/hermes/): los pasos de configuración, los permisos y los límites de este agente.
- [Reiniciar, reanudar y bifurcar](/docs/agents/restart-and-fork/): reinicie un agente que tiene su propio programa.
- [Sus máquinas (Workers)](/docs/machines/workers/): reinicie el propio LeapMux en una máquina.
