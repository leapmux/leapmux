---
title: "Opciones de SSH y claves de host"
description: "Configure el usuario, el puerto, la clave, la carpeta, el transporte y el origen del programa de una máquina SSH, y vea qué claves de host acepta LeapMux."
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

Esta página explica las opciones de una máquina a la que LeapMux [se conecta por SSH](/docs/machines/ssh-hosts/) y las reglas para su clave de host. La mayoría de las máquinas no necesitan ninguna opción, porque LeapMux lee su `~/.ssh/config`.

Un Worker ejecuta `ssh` por usted. Esta página lo llama “gateway”. En modo Solo, el gateway es su propio equipo. Para otros tipos de instalación, consulte [Elegir la máquina que ejecuta ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

## Opciones avanzadas {#advanced-options}

En el formulario **Connect SSH Host**, haga clic en **Advanced Options**. Para abrir el formulario de una máquina guardada, seleccione **Edit SSH Host…** en su menú de la sección **Workers**. Un campo vacío usa el valor de su `~/.ssh/config`.

| Opción | Qué hace | Valor predeterminado |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | Sustituyen los valores de su configuración SSH | |
| **Identity file** | La clave privada que se usa. Debe estar en `~/.ssh`. | |
| **Remote dir** | Dónde guarda LeapMux su programa y sus datos en la máquina | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [Cómo llega el programa de LeapMux a la máquina](#binary-source) | **Auto** |
| **Transport** | [Cómo accede la máquina al Hub](#transport) | **Auto** |
| **Auto-connect when LeapMux starts** | Conecta la máquina cada vez que se inicia LeapMux | Desactivada |
| **Forward local SSH agent** | Permite que los programas de la máquina usen las claves SSH de usted. Use esta opción solo con una máquina en la que confíe. | Desactivada |
| **Require non-interactive SSH only** | Nunca pide una contraseña ni una frase de contraseña | Desactivada |

## Transporte {#transport}

El transporte es el camino entre la máquina y el Hub, el componente de LeapMux que transmite los mensajes. **Auto** siempre usa **SSH bridge**.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| Camino del tráfico | A través de la conexión SSH | De la máquina al Hub |
| A qué debe poder acceder la máquina | A nada | A la dirección HTTP o HTTPS del Hub |
| Cuando el gateway está apagado | No puede acceder a la máquina | Puede seguir accediendo a la máquina |
| Después de **Disconnect SSH** | La máquina está sin conexión | La máquina sigue en línea |

Seleccione **Direct** cuando use un Hub en un servidor, la máquina pueda abrir la dirección de ese Hub y usted quiera acceder a la máquina mientras el gateway está apagado.

### Direct en modo Solo {#direct-in-solo-mode}

En modo Solo, conserve **Auto**. En este modo, el Hub se ejecuta en su propio equipo, por lo que no puede acceder a la máquina mientras este equipo está apagado. **Direct** no cambia esta situación.

Si aun así quiere usar **Direct**, primero asigne a su equipo una dirección que la máquina pueda abrir:

1. [Añada una dirección de red](/docs/machines/phone-and-other-devices/) a la que la máquina pueda acceder. Seleccione una sola dirección, no **All interfaces**.
2. Si usa `leapmux up` o si añadió varias direcciones, abra **Preferences → Administration → General**. Establezca en **Public base URL** la dirección para la máquina, por ejemplo, `http://192.168.1.20:4327`.

Sin estos pasos, la máquina no recibe ninguna dirección o recibe una con `127.0.0.1` o `localhost`. Una dirección así funciona solo en su propio equipo, por lo que la máquina nunca llega a estar en línea.

## Origen del binario {#binary-source}

LeapMux necesita su propio programa en la máquina. **Auto** usa el primer origen que funciona:

1. Una copia que LeapMux puso antes en la máquina y que es de la misma versión
2. Un comando `leapmux` instalado en la máquina y de la misma versión
3. El programa del gateway, si ambas máquinas tienen el mismo sistema
4. Una descarga de la versión publicada, que hace la propia máquina o el gateway

Las demás opciones limitan el origen del programa:

| Opción | Qué usa LeapMux |
| --- | --- |
| **Upload** | La copia que LeapMux puso antes en la máquina. Si no hay ninguna, el gateway envía el programa, por lo que la máquina no necesita acceso a internet. |
| **Download** | La copia que LeapMux puso antes en la máquina. Si no hay ninguna, la propia máquina descarga la versión publicada. |
| **Existing** | Solo el comando `leapmux` que está instalado en la máquina. Debe tener la misma versión que LeapMux en el gateway. |

Después de [una actualización](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine), LeapMux conserva el programa actualizado para esta máquina, incluso si usted cambia **Binary source**. Para sustituirlo, ejecute `leapmux ssh update <host>` en una terminal fuera de LeapMux.

## Claves de host {#host-keys}

Una clave de host demuestra que un servidor es la máquina que usted espera. El ajuste `StrictHostKeyChecking` de la configuración SSH del gateway decide qué hace LeapMux con una clave nueva y con una clave que cambió:

| Ajuste | Clave nueva | Clave que cambió |
| --- | --- | --- |
| `ask` o `yes`, también cuando no hay ningún valor | LeapMux le pregunta | Se rechaza |
| `accept-new` | Se acepta | Se rechaza |
| `no` u `off` | Se acepta | Se acepta, pero, en ese caso, SSH rechaza las contraseñas y el reenvío del agente SSH |

Cuando LeapMux le pregunte por una clave nueva, [compare la huella digital](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) antes de aceptarla. Cuando LeapMux rechace una clave que cambió, siga los pasos de [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).

## Páginas relacionadas {#related}

- [Añadir una máquina por SSH](/docs/machines/ssh-hosts/): conecte, desconecte y actualice una máquina.
- [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): los mensajes de error de una conexión SSH.
- [Modelo de confianza](/docs/security/trust-model/#machines-over-ssh): qué puede hacer un Hub comprometido a través de un gateway.
- [Comandos para SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): las opciones de la línea de comandos para estos ajustes.
