---
title: "Configuración"
description: "Defina las opciones de un Hub o un Worker, vea qué valor prevalece y elija direcciones de escucha, proxies de confianza, base de datos y límites."
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

Esta guía muestra dónde se define una opción de un Hub o de un Worker, y qué valor prevalece cuando se define dos veces. Después, le ayuda a elegir las direcciones, la base de datos y los límites de un Hub. La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) enumera todas las opciones.

Si usa LeapMux en un solo equipo, no necesita ninguna configuración.

## Dos lugares para las opciones {#two-places-for-options}

| | Opciones de inicio | Ajustes del Hub |
| --- | --- | --- |
| Ejemplos | Direcciones de escucha, directorio de datos, base de datos, todas las opciones de un Worker | Dirección pública, registro de usuarios, correo electrónico, proxies de confianza, límites |
| Dónde están | Archivo de configuración, variables de entorno y opciones de la línea de comandos | La base de datos del Hub |
| Cómo se cambian | Edite el archivo y reinicie | **Preferences → Administration**, o `leapmux admin settings` |
| Cuándo se aplica un cambio | Después del reinicio | De inmediato, con [dos excepciones](/docs/self-hosting/configuration-reference/#hub-settings) |

## Definir una opción de inicio {#set-a-startup-option}

1. Cree el archivo de configuración del modo, o ábralo. El modo es `hub`, `worker`, `solo` o `dev`:

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. Añada la opción, por ejemplo en `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   log_level: debug
   ```

3. Reinicie LeapMux. En `worker`, `solo` y `dev`, un reinicio finaliza los agentes y shells en ejecución, así que compruebe que no haya nada importante en marcha.

   ```bash
   leapmux daemon hub restart
   ```

4. Compruebe el resultado. La línea `Readiness` indica `ready`.

   ```bash
   leapmux daemon hub status
   ```

LeapMux no muestra ningún mensaje sobre una clave que no conoce. Si una opción no tiene efecto, compruebe primero cómo está escrita.

En Windows, el archivo es `%APPDATA%\leapmux\<mode>\<mode>.yaml`. La página [Referencia de la CLI](/docs/reference/cli-reference/) indica la ubicación de todos los archivos.

### Usar otro archivo u otro directorio de datos {#use-another-file-or-another-data-directory}

Use `--config <path>` para indicar un archivo en otra ubicación. El directorio de datos no se traslada con el archivo. Defínalo con `data_dir` en el archivo o con `--data-dir`.

El directorio de datos identifica la instancia. Use el mismo `--config` o `--data-dir` en todos los comandos posteriores, como `status`, `logs` y `restart`. Ejecute estos comandos también con la misma cuenta del sistema operativo. Con `sudo`, el directorio predeterminado es el de `root`, por lo que el comando encuentra otra instancia o ninguna.

`leapmux recover` usa un archivo de configuración solo cuando usted lo indica con `--config`. Si su archivo cambia el directorio de datos, la base de datos o la ubicación del archivo de claves, use `--config`, incluso con el archivo predeterminado. La sección [Seleccionar el Hub](/docs/self-hosting/recover/#select-the-hub) explica el motivo.

## Qué valor prevalece {#which-value-wins}

Si define una opción en varios lugares, LeapMux usa el primero de estos valores:

1. La opción de la línea de comandos, como `--log-level debug`
2. La variable de entorno, como `LEAPMUX_HUB_LOG_LEVEL=debug`
3. El archivo de configuración
4. El valor predeterminado

Dos reglas sorprenden a muchos administradores:

- **Un servicio en segundo plano recuerda sus opciones de la línea de comandos.** Cuando añade una opción a `leapmux daemon hub start` o `restart`, LeapMux la guarda. Desde entonces, esa opción prevalece sobre el archivo de configuración en cada inicio. Para un servicio, es preferible el archivo de configuración. La página [Ejecutar como servicio](/docs/self-hosting/services/) muestra cómo cambiar las opciones guardadas.
- **Un servicio en segundo plano no ve las variables de su shell.** Indíquele un archivo con `--environment-file`. Consulte [Ejecutar como servicio](/docs/self-hosting/services/).

## Ejemplo: un Hub con PostgreSQL {#example-a-hub-with-postgresql}

Este Hub acepta conexiones solo desde su propia máquina, porque delante de él hay un [proxy inverso](/docs/self-hosting/reverse-proxy/) con HTTPS. Ejecute los comandos con la cuenta que ejecuta el Hub.

1. Cree el archivo de configuración y permita que solo esta cuenta lo lea, porque contendrá una contraseña:

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. Abra el archivo en un editor y añada estas líneas. Reemplace la contraseña y el host de la base de datos. Si la contraseña contiene un carácter especial, escríbalo como en una URL, por ejemplo `%40` en lugar de `@`.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. Cree el administrador. Sin `--config`, este comando crea la cuenta en una base de datos SQLite nueva y no en PostgreSQL:

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Inicie el Hub. Lee el archivo predeterminado sin que usted indique ninguna opción:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

El Hub sigue guardando su archivo de claves, `encryption.key`, en el directorio de datos de esta máquina. [Haga una copia de seguridad](/docs/self-hosting/upgrade-backup-remove/) de ese archivo junto con la base de datos.

La [Lista de comprobación para producción](/docs/self-hosting/production-checklist/) enumera los demás pasos para un Hub que usan varias personas. Para Docker, consulte [Ejecutar en un contenedor](/docs/self-hosting/containers/).

## Ejemplo: un Worker en una máquina pequeña {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

Después de un reinicio, este Worker inicia sus agentes uno tras otro, para que no llenen la memoria al mismo tiempo. No abre pestañas de navegador. La dirección del Hub no está en este archivo, porque la guarda [el registro](/docs/machines/outbound-worker/).

## Direcciones de escucha {#listen-addresses}

`listen` es la lista de las direcciones en las que escucha el Hub. Cada entrada es una dirección TCP o un socket local para programas de la misma máquina.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| Modo | Dirección predeterminada | Quién debe iniciar sesión |
| --- | --- | --- |
| `hub`, `dev` | `:4327`, es decir, todas las redes de la máquina | Todos los usuarios |
| `solo` | `127.0.0.1:4327`, es decir, solo este equipo | Cualquiera que use un navegador web, después de que usted establezca una contraseña |

- **Su lista reemplaza el valor predeterminado.** Con `listen: ["127.0.0.1:8080"]`, el Hub no escucha en el puerto 4327.
- **El Hub siempre tiene un socket local.** Si su lista no incluye ninguno, LeapMux añade su socket predeterminado. Una lista que contiene solo un socket desactiva TCP.
- **El socket local de `solo` no requiere iniciar sesión,** pero solo la cuenta del sistema operativo que ejecuta LeapMux puede usarlo. En `hub` y `dev`, los programas también deben iniciar sesión cuando lo usan.
- **Si elige otro socket,** el comando `leapmux` no lo encuentra por sí solo. Añada `--hub unix:/home/leapmux/hub.sock`. El directorio del socket debe existir. En Windows, un socket es una canalización con nombre: `npipe:<name>`.
- **Si LeapMux muestra “the default local socket of the Hub … is … bytes”,** la ruta del socket es demasiado larga para el sistema. Asigne a la variable `LEAPMUX_RUNTIME_DIR` un directorio con una ruta más corta.

Para ver las direcciones en uso, ejecute `leapmux admin network status`.

En `solo`, puede añadir direcciones en la aplicación sin reiniciar. Consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).

## Proxies inversos de confianza {#trusted-reverse-proxies}

Detrás de un proxy inverso, todas las conexiones llegan desde el proxy. El proxy comunica al Hub la dirección real del usuario en un encabezado. Cualquier cliente puede enviar un encabezado así, por lo que el Hub lo ignora hasta que usted indique en qué proxies confiar.

Si su proxy escribe el encabezado `Forwarded` y no `X-Forwarded-For`, [seleccione ese encabezado](#how-the-hub-reads-the-headers) antes de añadir el proxy. De lo contrario, el Hub lee un `X-Forwarded-For` escrito por el cliente, y un cliente puede elegir su propia dirección.

Añada la dirección del proxy en **Preferences → Administration → Network Access → Trusted reverse proxies**, o con un comando:

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

A partir de entonces, el Hub usa la dirección real en sus límites de frecuencia y en la lista de sesiones. También sabe que el usuario se conectó por HTTPS, y establece cookies seguras. En ese caso, todos los usuarios cuya sesión todavía no tenga una cookie segura deben volver a iniciar sesión. Por eso, establezca primero la dirección pública, en [el orden que indica la página del proxy](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies).

Puede escribir una entrada de estas formas:

| Forma | Ejemplo |
| --- | --- |
| Una dirección | `192.0.2.10`, `2001:db8::10` |
| Una red | `192.168.0.0/24`, `2001:db8::/64` |
| Un rango | `192.168.0.1-192.168.0.100`, o en forma abreviada `192.168.0.1-100` |
| Un proveedor | `cloudflare`, `cloudfront` |

La lista admite como máximo 32 entradas, y las entradas no deben solaparse entre sí.

{{< callout type="warning" >}}
Con `cloudflare` y `cloudfront`, el Hub confía en todos los clientes de ese proveedor, no solo en la cuenta que tiene usted. Permita las conexiones a su servidor únicamente desde su propia distribución, o active en el proveedor las solicitudes autenticadas al origen.
{{< /callout >}}

Los rangos de direcciones de los dos proveedores forman parte de LeapMux. LeapMux no descarga rangos nuevos, así que añada usted mismo las direcciones que falten.

### Cómo lee el Hub los encabezados {#how-the-hub-reads-the-headers}

- El Hub lee solo el encabezado que selecciona `trusted_proxy_header`. El valor predeterminado es `X-Forwarded-For` junto con `X-Forwarded-Proto`, los encabezados que escribe la mayoría de los proxies.
- Si su proxy escribe `Forwarded` en su lugar, selecciónelo en **Preferences → Administration → Network Access → Header of the trusted proxies** o con `leapmux admin settings set trusted_proxy_header forwarded`. Hágalo antes de añadir la dirección del proxy. Su proxy debe reemplazar este encabezado. De lo contrario, un cliente puede elegir su propia dirección.
- El Hub lee la lista de direcciones de derecha a izquierda y toma la primera dirección que no sea de confianza.
- Si el encabezado tiene un formato incorrecto, o si todas sus direcciones son de confianza, el Hub no conoce la dirección del usuario. Nunca prueba con el otro encabezado.

## Elegir una base de datos {#choose-a-database}

`storage.type` selecciona la base de datos del Hub. LeapMux crea y actualiza las tablas cuando se inicia el Hub. Ningún comando traslada los datos de un tipo a otro, así que elija antes de invitar a otros usuarios.

| `storage.type` | Cuándo elegirlo |
| --- | --- |
| `sqlite` (predeterminado) | Usted ejecuta el Hub en un solo servidor. SQLite no necesita ningún otro programa. |
| `postgres` | Quiere una base de datos externa, por ejemplo con copias de seguridad administradas. Es la mejor opción cuando varias personas usan el Hub. |
| `mysql` | Su equipo de trabajo ya usa MySQL. |
| `cockroachdb`, `yugabytedb`, `tidb` | Su equipo de trabajo ya usa esta base de datos. TiDB requiere [más preparación](/docs/self-hosting/configuration-reference/#mysql-and-tidb). |

La página [Referencia de configuración](/docs/self-hosting/configuration-reference/#storage-backends) muestra la forma de la dirección de cada base de datos.

{{< callout type="warning" >}}
**Ejecute un solo Hub por cada base de datos.** Un segundo Hub no se inicia, ni siquiera con PostgreSQL. Una base de datos externa le ofrece mejores copias de seguridad, pero no permite un segundo Hub para repartir la carga.
{{< /callout >}}

[Después de un cierre inesperado](/docs/self-hosting/services/#after-a-crash), espere 30 segundos antes de volver a iniciar el Hub. Los modos `solo` y `dev` esperan automáticamente.

## Límites por usuario {#limits-for-each-user}

El ajuste `limits` protege el Hub frente a un usuario que haga un uso excesivo. La mayoría de los equipos de trabajo nunca alcanzan los valores predeterminados.

- **`max_connections_per_user`** es `32`. Una ventana abierta de la aplicación web usa dos conexiones, sea cual sea el número de Workers. Por tanto, el valor predeterminado es suficiente para 16 ventanas. También cuentan los comandos `leapmux` en ejecución y los túneles. Una ventana que muestra una pestaña de navegador o una pestaña de Computer abre una conexión más para el video. El Hub cuenta estas conexiones por separado, con el mismo límite. Cuando un usuario alcanza un límite, el Hub rechaza la siguiente conexión de ese tipo y mantiene las que están abiertas.
- **`max_workers_per_user`** es `64`. También cuenta una máquina a la que LeapMux se conecta por SSH. Un usuario que ha alcanzado el límite no puede añadir otra máquina.

Este comando permite 64 conexiones. `0` desactiva un límite.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

El Hub también limita la memoria que pueden usar las conexiones lentas. Elige la cantidad automáticamente, y [Memoria para conexiones lentas](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) explica cuándo cambiarla.

## Páginas relacionadas {#related}

- [Referencia de configuración](/docs/self-hosting/configuration-reference/): todas las claves, opciones de la línea de comandos y ajustes.
- [Proxy inverso](/docs/self-hosting/reverse-proxy/): HTTPS delante del Hub, con archivos probados.
- [Ejecutar como servicio](/docs/self-hosting/services/): iniciar, detener y modificar un servicio en segundo plano.
- [Modelo de confianza](/docs/security/trust-model/): lo que puede ver el Hub.
