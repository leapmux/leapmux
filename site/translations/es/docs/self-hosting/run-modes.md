---
title: "Modos de ejecución"
description: "Compare los cuatro modos del comando leapmux (hub, worker, solo y dev): qué componentes ejecuta cada uno, quién debe iniciar sesión y qué funciones ofrece."
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

El comando `leapmux` tiene cuatro modos. El modo determina qué componentes de LeapMux se ejecutan en una máquina y quién debe iniciar sesión. Esta página compara los modos para la persona que administra un servidor.

Si solo quiere saber cómo ejecutar LeapMux para uso propio, consulte en su lugar [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/).

## Los cuatro modos {#the-four-modes}

| Modo | Qué se ejecuta | Uso |
| --- | --- | --- |
| `hub` | El servidor en el que inician sesión los usuarios, sin agentes | Sus propias máquinas detrás de firewalls, o varias personas |
| `worker` | El programa que ejecuta agentes y terminales, conectado a un Hub | Cada máquina donde esté su código |
| `solo` | Un Hub y un Worker en un solo programa, para una sola persona | Su propio equipo |
| `dev` | Un Hub y un Worker en un solo programa, con cuentas | Una prueba, o un único contenedor para todo |

Inicie un modo con `leapmux daemon <mode> start`, por ejemplo:

```bash
leapmux daemon hub start
```

`leapmux up` y `leapmux down` son formas abreviadas de `leapmux daemon solo start` y `leapmux daemon solo stop`. De este modo, LeapMux se ejecuta como [un servicio en segundo plano](/docs/self-hosting/services/). [En un contenedor](/docs/self-hosting/containers/), la variable `LEAPMUX_MODE` selecciona el modo.

{{< callout type="warning" >}}
Un Hub nuevo en el modo `hub` o `dev` pertenece a la primera persona que lo abre. De forma predeterminada, ambos modos escuchan además en todas las redes de la máquina. [Cree el administrador](/docs/self-hosting/recover/#create-the-first-administrator) antes de iniciar el Hub.
{{< /callout >}}

## Red e inicio de sesión {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| Escucha en | `:4327`, todas las redes | Nada | `127.0.0.1:4327`, solo este equipo | `:4327`, todas las redes |
| Inicio de sesión en un navegador web | Una cuenta | | La contraseña de la cuenta `solo`, que usted establece en la primera visita | Una cuenta |
| Inicio de sesión en el mismo equipo a través del socket local | Una cuenta | | Ninguno | Una cuenta |
| Añadir una dirección sin reiniciar | No | | Sí, en **Network Access** | No |

Solo la cuenta del sistema operativo que ejecuta LeapMux puede usar el socket local de `solo`. LeapMux Desktop en modo Solo usa este socket y, de forma predeterminada, no abre ningún puerto de red. Para acceder a una instancia de `solo` desde otro dispositivo, consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).

## Funciones de cada modo {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| Su propio Worker, sin registro | No | Sí | Sí |
| Pueden conectarse [más Workers](/docs/machines/outbound-worker/) | Sí | Sí | Sí |
| Varias cuentas | Sí | No | Sí |
| Los usuarios nuevos pueden registrarse por su cuenta | Desactivado de forma predeterminada | No | Activado de forma predeterminada |
| [Llaves de acceso](/docs/security/authentication/) y [proveedores de inicio de sesión](/docs/self-hosting/sign-in-providers/) | Sí | No | Sí |
| Correo electrónico, recuperación de cuentas y protección contra bots | Sí | No | Sí |
| [Acceso para aplicaciones](/docs/self-hosting/app-authorization/) | Sí | Sí | Sí |
| [PostgreSQL, MySQL y otras bases de datos](/docs/self-hosting/configuration/) | Sí | Sí | Sí |

Para varias personas, use `hub` y ejecute los Workers en otras máquinas. En el modo `dev`, los agentes se ejecutan con la misma cuenta del sistema operativo que el Hub, por lo que pueden leer su base de datos y sus claves.

## Archivos de cada modo {#files-of-each-mode}

Cada modo tiene su propio archivo de configuración y su propio directorio de datos:

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- El archivo de configuración es opcional. La página [Configuración](/docs/self-hosting/configuration/) lo explica.
- En `solo` y `dev`, el directorio de datos contiene los directorios `hub/` y `worker/`. Manténgalos juntos cuando copie o traslade los datos.
- Un directorio de datos pertenece a un solo modo. No puede iniciar `hub` con los datos de `solo`, y ningún comando convierte los datos.

La página [Referencia de la CLI](/docs/reference/cli-reference/) enumera todas las rutas, también para Windows.

## Páginas relacionadas {#related}

- [Alojar un Hub en su servidor](/docs/guides/host-a-hub/): cómo instalar `hub` y dos Workers de principio a fin.
- [Ejecutar como servicio](/docs/self-hosting/services/): arranque, estado, logs y ajustes de un modo.
- [Referencia de configuración](/docs/self-hosting/configuration-reference/): todas las opciones de cada modo.
- [`leapmux daemon`](/docs/reference/commands/daemon/): todos los comandos y opciones de cada modo.
