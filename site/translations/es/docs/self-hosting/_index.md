---
title: "Autoalojamiento"
description: "Aloje un Hub de LeapMux para varias personas o para sus propias máquinas: configuración, HTTPS, cuentas, Workers, copias de seguridad y actualizaciones."
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

Esta sección está dirigida a la persona que administra un Hub, el servidor al que se conectan varias personas o sus propias máquinas. Si usa LeapMux en un solo equipo, con LeapMux Desktop o `leapmux up`, no la necesita.

Empiece por [Alojar un Hub en su servidor](/docs/guides/host-a-hub/), una guía que parte de un servidor vacío y llega a un Hub con HTTPS y dos Workers. Después, siga la [Lista de comprobación para producción](/docs/self-hosting/production-checklist/) antes de que otras personas inicien sesión.

## Instalar y ejecutar el Hub {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="Lista de comprobación para producción" icon="check-circle" subtitle="Qué debe cumplirse antes de que otras personas usen el Hub." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="Modos de ejecución" icon="server" subtitle="Qué ejecutan hub, worker, solo y dev, y quién debe iniciar sesión." >}}
  {{< card link="/docs/self-hosting/services/" title="Ejecutar como servicio" icon="play" subtitle="Arranque al iniciar sesión o con el sistema, estado, logs y ajustes guardados." >}}
  {{< card link="/docs/self-hosting/containers/" title="Ejecutar en un contenedor" icon="cube" subtitle="Docker y Compose, una imagen propia con un agente, y el usuario del contenedor." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="Actualizar, hacer copias de seguridad y desinstalar" icon="refresh" subtitle="Guarde los datos, instale una versión nueva y vuelva a la anterior." >}}
{{< /cards >}}

## Configurar el Hub {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="Configuración" icon="cog" subtitle="Dónde definir una opción, qué valor prevalece y qué base de datos elegir." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="Referencia de configuración" icon="document-text" subtitle="Todas las opciones, ajustes, endpoints de comprobación de estado y métricas." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="Proxy inverso" icon="globe-alt" subtitle="HTTPS con Caddy, nginx, Traefik, HAProxy o Apache." >}}
{{< /cards >}}

## Administrar personas y máquinas {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Administrar los Workers" icon="chip" subtitle="Registre máquinas desde un script, y trasládelas o elimínelas." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Navegador en un Worker" icon="desktop-computer" subtitle="Prepare una máquina para las pestañas de navegador." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="Proveedores de inicio de sesión" icon="key" subtitle="Inicie sesión con GitHub, Google, Apple o la cuenta de su empresa." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="Autorización de aplicaciones" icon="shield-check" subtitle="Decida qué aplicaciones pueden solicitar acceso a sus usuarios." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="Administrar un Hub en ejecución" icon="terminal" subtitle="Cree cuentas, cierre sesiones y emita tokens." >}}
  {{< card link="/docs/self-hosting/recover/" title="Recuperar el acceso" icon="support" subtitle="Cree el primer administrador o resuelva la situación cuando nadie pueda iniciar sesión." >}}
{{< /cards >}}

Antes de abrir el Hub a otras personas, lea también [Modelo de confianza](/docs/security/trust-model/), que indica qué puede ver el Hub.

## Dónde cambiar cada cosa {#where-to-change-what}

LeapMux se administra desde tres lugares. La aplicación y `leapmux admin` requieren un Hub en ejecución y un administrador que pueda iniciar sesión. `leapmux recover` no requiere ninguna de las dos cosas: trabaja directamente con los archivos del Hub, en el servidor.

| Tarea | En la aplicación | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| Cambiar los ajustes del Hub, como el registro de usuarios, el correo electrónico y los límites | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | No |
| Ver las direcciones de escucha | Solo en el modo `solo`: **Network Access** | `network status` | No |
| Configurar proveedores de inicio de sesión | No | `idp` | No |
| Administrar aplicaciones para todos los usuarios | **Hub-Wide Apps** | `app` | No |
| Crear, modificar y eliminar cuentas | No | `user` | `create-admin` para el primer administrador, y `reset-password` |
| Cerrar sesiones y revocar tokens de otras personas | No | `session`, `api-token`, `delegation-token` | No |
| Administrar Workers y claves de registro | Los suyos, en la sección **Workers** | `worker` para todos los usuarios | No |
| Cambiar las claves de cifrado | No | No | `encryption-key` |
| Comprobar o actualizar el esquema de la base de datos | No | No | `db` |

En los modos `hub` y `dev`, las direcciones de escucha se cambian en el [archivo de configuración](/docs/self-hosting/configuration/).
