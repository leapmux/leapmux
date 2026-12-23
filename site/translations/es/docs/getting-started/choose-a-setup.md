---
title: "Elegir un tipo de instalación"
description: "Decida cómo ejecutar LeapMux: la aplicación o leapmux up en un equipo, más máquinas por SSH, un Hub para máquinas detrás de un firewall o para varias personas."
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

Esta página le ayuda a decidir cómo ejecutar LeapMux. Si tiene dudas, empiece con LeapMux Desktop en un solo equipo. Podrá añadir más máquinas después.

| Su situación | Tipo de instalación | Qué debe instalar | Inicio de sesión |
| --- | --- | --- | --- |
| Trabaja en un solo equipo | [LeapMux Desktop](#one-computer) con **Solo** | La aplicación de escritorio | Ninguno |
| Los agentes deben ejecutarse sin una aplicación abierta, o prefiere un navegador web | [`leapmux up`](#one-computer) | El comando `leapmux` | Una contraseña |
| Su código está en máquinas a las que accede por SSH | Una de las dos opciones anteriores, más [SSH](#more-machines) | En las demás máquinas, solo sus agentes de programación | Ninguno, o una contraseña |
| Su código está en otra máquina que no tiene un puerto SSH abierto o que usa Windows | [Un Hub, y un Worker en cada máquina](#more-machines) | El comando `leapmux` en un servidor y en cada máquina | Una cuenta |
| Varias personas usan LeapMux | [Un Hub para el equipo de trabajo](#a-team) | El comando `leapmux` en un servidor y en cada máquina | Una cuenta para cada persona |

El Hub es el servidor que gestiona el inicio de sesión y transmite los mensajes. Un Worker es el programa que ejecuta los agentes en una máquina. La página [Cómo funciona LeapMux](/docs/getting-started/how-it-works/) explica ambos. El modo Solo ejecuta un Hub y un Worker juntos, por lo que no necesita configurarlos.

## Un solo equipo {#one-computer}

Tanto LeapMux Desktop como `leapmux up` usan el modo Solo. Muestran la misma interfaz, y se diferencian en la forma de ejecutarse:

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| Dónde se ve | En su propia ventana | En un navegador web |
| Al cerrar la ventana | LeapMux se cierra, a menos que active el icono de la bandeja (en macOS, el icono de la barra de menús) | LeapMux sigue en marcha |
| Al cerrar la sesión del equipo | LeapMux se detiene | LeapMux se detiene, o sigue en marcha con `--startup=boot` |
| Red | No abre ningún puerto de red | Escucha en `127.0.0.1:4327`, solo para este equipo |
| Contraseña | Ninguna | Se establece en la primera visita |

Elija LeapMux Desktop para el equipo en el que trabaja. Elija `leapmux up` para un equipo en el que los agentes deban ejecutarse cuando nadie haya iniciado sesión, como un servidor doméstico. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) los compara en detalle.

Ambos guardan sus datos en la misma carpeta, de modo que contienen los mismos espacios de trabajo y solo uno de ellos puede ejecutarse a la vez. Salga de LeapMux Desktop antes de ejecutar `leapmux up`. Para usar la ventana de escritorio con `leapmux up`, seleccione **Distributed** en la pantalla de inicio y escriba `http://127.0.0.1:4327`.

`leapmux up` instala un servicio que se inicia de nuevo cada vez que usted inicia sesión o cada vez que arranca el equipo. Si quiere volver a usar solamente LeapMux Desktop, [elimine antes este servicio](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up).

Para instalar cualquiera de los dos, consulte [Instalar LeapMux](/docs/getting-started/installation/).

## Más máquinas {#more-machines}

Un agente se ejecuta en la máquina donde está su código. Instale sus agentes de programación en esa máquina e inicie sesión en ellos allí. LeapMux no los copia desde su equipo.

Puede añadir una máquina de dos formas:

| | [Por SSH](/docs/machines/ssh-hosts/) | [Con una conexión saliente](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| Qué necesita | Su equipo accede a la máquina por SSH | La máquina accede a su Hub. También funciona una instalación en modo Solo, después de [añadir una dirección de red](/docs/machines/phone-and-other-devices/). |
| Cómo llega LeapMux a la máquina | LeapMux se instala por sí solo | Usted instala el comando `leapmux` |
| ¿Necesita un Hub en un servidor? | No | Solo para usar la máquina mientras su propio equipo está apagado |
| Sistemas | Linux (x64, ARM64), macOS con Apple silicon | Linux, macOS con Apple silicon, Windows |
| Puertos abiertos en la máquina | SSH | Ninguno |
| Cuando su equipo se suspende | Los agentes siguen en marcha, y podrá volver a acceder a ellos cuando el equipo se reactive | Los agentes siguen en marcha. Con un Hub en un servidor, puede acceder a ellos desde cualquier otro dispositivo. |

Elija SSH si ya se conecta a la máquina con `ssh`. Funciona con LeapMux Desktop y con `leapmux up`.

Elija la conexión saliente cuando la máquina esté detrás de un firewall o de un router doméstico, cuando la máquina use Windows o cuando usted deba acceder a ella mientras su propio equipo está apagado. La máquina se conecta a uno de estos Hubs:

- **Un Hub en un servidor:** Puede usar la máquina en cualquier momento y desde todos los dispositivos. La página [Alojar un Hub en su servidor](/docs/guides/host-a-hub/) describe toda la instalación, de principio a fin.
- **LeapMux en su propio equipo, en modo Solo:** Esta opción funciona cuando la máquina puede acceder a una dirección de red de su equipo, por ejemplo, en la misma red doméstica o VPN. [Añada primero esa dirección](/docs/machines/phone-and-other-devices/). Puede usar la máquina solo mientras LeapMux se ejecuta en su equipo.

Cuando LeapMux Desktop está conectado a un Hub, también puede ejecutar agentes en su propio equipo. Active **Run local Worker on this device** en **Preferences → Desktop**.

## Un teléfono o un segundo equipo {#a-phone-or-a-second-computer}

Todos los dispositivos que abren el mismo Hub muestran los mismos espacios de trabajo.

- **Con una instalación en modo Solo:** Establezca una contraseña y configure LeapMux para que escuche en una dirección de red. La página [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/) contiene los pasos y las reglas de seguridad.
- **Con un Hub en un servidor:** Abra su dirección en el navegador del dispositivo e inicie sesión.

## Un equipo de trabajo {#a-team}

Ejecute un solo Hub en un servidor. Cada persona recibe una cuenta y añade las máquinas que usa. LeapMux mantiene separadas las cuentas: nadie ve los espacios de trabajo, los agentes ni las terminales de otra persona, y no hay forma de compartirlos.

1. Empiece por [Alojar un Hub en su servidor](/docs/guides/host-a-hub/).
2. Antes de que lo usen otros usuarios, revise la [Lista de comprobación para producción](/docs/self-hosting/production-checklist/).

Un Hub empieza vacío. Los espacios de trabajo de su instalación en modo Solo no se trasladan a él.

Para hacer pruebas, o para tener todo en un solo contenedor, el modo `dev` ejecuta un Hub y un Worker juntos, con cuentas e inicio de sesión. Consulte [Modos de ejecución](/docs/self-hosting/run-modes/).

## Siguientes pasos {#next-steps}

- [Instalar LeapMux](/docs/getting-started/installation/): obtenga la aplicación de escritorio o el comando `leapmux`.
- [Añadir una máquina por SSH](/docs/machines/ssh-hosts/): ejecute agentes en una máquina a la que accede con `ssh`.
- [Alojar un Hub en su servidor](/docs/guides/host-a-hub/): ejecute un Hub para usted o para un equipo de trabajo.
