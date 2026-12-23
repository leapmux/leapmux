---
title: "Referencia de configuración"
description: "Cada clave, opción y variable de entorno del Hub y del Worker, cada ajuste del Hub con sus límites, los endpoints de comprobación de estado y las métricas."
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

Esta página enumera todas las opciones del Hub y del Worker de LeapMux, con su valor predeterminado y sus límites. La página [Configuración](/docs/self-hosting/configuration/) explica dónde se define una opción y qué valor prevalece.

Un script puede leer las mismas tablas en formato JSON en [`/config-reference.json`](/config-reference.json).

{{< table-filter placeholder="Filtrar por clave, opción o métrica..." >}}

## Cómo leer las tablas {#how-to-read-the-tables}

- **Clave de configuración:** la clave del archivo de configuración YAML. Una clave con un punto está anidada, de modo que `storage.type` es `type` dentro de `storage`.
- **Opción de la CLI:** la opción de [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/).
- **Variable de entorno:** la clave en mayúsculas, con un prefijo. Para `hub`, `solo` y `dev`, el prefijo es `LEAPMUX_HUB_`, de modo que `log_level` pasa a ser `LEAPMUX_HUB_LOG_LEVEL`. Para un Worker, el prefijo es `LEAPMUX_WORKER_`. Una clave con un punto no tiene variable de entorno. `LEAPMUX_HUB_LISTEN` admite varias direcciones separadas por comas.

### Duraciones {#durations}

Una clave como `agent_startup_timeout` admite un número con una unidad: `30s`, `1h30m` o `2d12h`. Las unidades son `ns`, `us`, `ms`, `s`, `m`, `h`, `d` y `w`. Un número sin unidad es una cantidad de segundos.

Los ajustes de la base de datos del Hub, como `timeouts`, admiten solo un número de segundos, sin unidad.

## Configuración del Hub {#hub-configuration}

Los modos `hub`, `solo` y `dev` leen estas opciones.

### Opciones del servidor {#server-options}

| Clave de configuración | Opción de la CLI | Valor predeterminado | Significado |
| --- | --- | --- | --- |
| `listen` | `--listen` (repetible) | `:4327`, o `127.0.0.1:4327` en `solo` | Las direcciones en las que escucha el Hub. Consulte [Direcciones de escucha](/docs/self-hosting/configuration/#listen-addresses). |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | El directorio de la base de datos, las claves y los archivos de bloqueo. |
| `encryption_key_path` | `--encryption-key-path` (solo en `hub`) | `{data_dir}/encryption.key` | El archivo con las claves de cifrado y el pepper de los tokens. Use una ruta absoluta. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn` o `error`. |
| `dev_frontend` | `--dev-frontend` | *(vacío)* | La URL de un servidor de desarrollo del frontend. Solo para el desarrollo del propio LeapMux. |

- **Rutas relativas:** Un `data_dir` relativo parte del directorio del archivo de configuración. LeapMux usa `encryption_key_path` y `storage.sqlite.path` exactamente como usted los escribe. En esas dos claves no sustituye `~`, así que escriba siempre una ruta absoluta.
- **`solo` y `dev`:** El Hub usa `<data_dir>/hub/`, y su Worker usa `<data_dir>/worker/`. Por lo tanto, la base de datos es `<data_dir>/hub/hub.db`, y el archivo de claves es `<data_dir>/hub/encryption.key`.
- **`encryption_key_path` en `solo` y `dev`:** Defina esta clave en el archivo de configuración o con `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`.

### El Worker de `solo` y `dev` {#the-worker-of-solo-and-dev}

En `solo` y `dev`, el Hub ejecuta un Worker en el mismo proceso. Este Worker no tiene un archivo de configuración propio. Sus opciones están en `solo.yaml` o `dev.yaml`, son opciones de la CLI de `leapmux daemon solo start` o tienen el prefijo `LEAPMUX_HUB_`.

La columna “En los modos solo y dev” de las [tablas del Worker](#worker-configuration) muestra qué opciones admite este Worker. El modo `hub` no ejecuta ningún Worker. Rechaza estas opciones de la CLI e ignora estas claves en `hub.yaml`.

### Ajustes del Hub {#hub-settings}

Estos ajustes están en la base de datos del Hub. Cámbielos en **Preferences → Administration** o con [`leapmux admin settings`](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Un ajuste con campos admite un documento JSON. Cada campo que omita conserva su valor.

Todos los cambios se aplican de inmediato, excepto los de `max_message_size_bytes` y `queue_budget`. Estos dos se aplican después de reiniciar el Hub. El comando `leapmux` llama a los dos grupos `hot` y `restart`.

| Clave del ajuste | Valor | Valor predeterminado | Reglas |
| --- | --- | --- | --- |
| `public_url` | Cadena | *(vacío)* | La dirección que abren los usuarios, como `https://hub.example.com`. Solo el esquema, el host y el puerto, sin ruta ni barra final. |
| `secure_cookies` | Booleano | `false` | Usa cookies `__Host-`, que un navegador acepta solo por HTTPS. |
| `trusted_proxy_ranges` | Lista de cadenas | `[]` | 32 entradas como máximo. Consulte [Proxies inversos de confianza](/docs/self-hosting/configuration/#trusted-reverse-proxies). |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(vacío)* | Únicamente en `solo`. Como máximo, 8 direcciones con un puerto, como `192.168.1.20:4327`, o `*:4327` para todas las interfaces. No se admiten nombres de host. |
| `signup_enabled` | Booleano | `false`, pero `true` en `dev` | Permite que cualquier persona que pueda acceder al Hub cree una cuenta. |
| `session_duration_seconds` | Entero | `604800` (7 días) | Una sesión termina después de este tiempo sin uso. De `300` a `315360000` (10 años). |
| `open_app_registration` | Booleano | `false` | Permite que cualquier cliente registre una aplicación de OAuth. Consulte [Autorización de aplicaciones](/docs/self-hosting/app-authorization/). |

- **Al activar `secure_cookies`:** Todos los usuarios que ya habían iniciado sesión deben volver a hacerlo, excepto aquellos cuyo proxy de confianza ya indicaba `https`. Al desactivarlo, todos conservan su sesión.
- **Al añadir una entrada a `trusted_proxy_ranges`:** Mientras `secure_cookies` sea `false`, todos los usuarios que acceden a LeapMux a través de ese proxy deben volver a iniciar sesión si el proxy indica `https`. Al eliminar una entrada, todos conservan su sesión.
- **Sin `public_url`:** El Hub crea sus enlaces a partir de la primera dirección TCP de `listen`. Para `:4327`, `0.0.0.0:4327` y `[::]:4327`, el host es `localhost`. El esquema es `https` cuando `secure_cookies` es `true`, o cuando un proxy de confianza indica `https` para la solicitud.
- **En `solo`:** Los ajustes `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.elevation` y `rate_limit.email_change` no existen, porque hay una sola cuenta y no hay correo electrónico.

### Ajustes de correo electrónico {#email-settings}

| Clave del ajuste | Campo | Valor predeterminado | Reglas |
| --- | --- | --- | --- |
| `smtp` | `host` | *(vacío)* | El nombre del servidor de correo. |
| `smtp` | `port` | `587` | De `1` a `65535`. |
| `smtp` | `from_address` | *(vacío)* | El remitente de todos los correos electrónicos. |
| `smtp` | `username` | *(vacío)* | |
| `smtp` | `password` | *(vacío)* | Un secreto. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit` (puerto 465) o `none`. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | De `0` a `60`. Después de un correo electrónico fallido, la cuenta espera este tiempo hasta el siguiente. |
| `mail_limits` | `recipient_max` | `10` | De `0` a `1000` correos electrónicos a una misma dirección dentro del periodo. `0` significa que no hay límite. |
| `mail_limits` | `recipient_window_seconds` | `3600` | De `60` a `86400`. |

- **El correo electrónico está activado cuando tanto `host` como `from_address` tienen un valor.** A partir de entonces, todo usuario que no sea administrador debe verificar una dirección de correo electrónico. Esto incluye a los usuarios que crearon su cuenta antes.
- **Defina la contraseña con `set-secret`:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. El Hub cifra los secretos, y ningún comando vuelve a mostrarlos.
- **`tls_mode: none` con un nombre de usuario** funciona solo con un servidor de correo en `localhost`. Con cualquier otro servidor, el Hub lo rechaza, porque la contraseña atravesaría la red sin cifrado.
- **`recipient_max`** cuenta `alice+a@example.com` y `alice+b@example.com` como una sola dirección.

### Límites y tiempos de espera {#limits-and-timeouts}

| Clave del ajuste | Campo | Valor predeterminado | Reglas |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | De `1` a `86400`. El tiempo máximo de una solicitud a la API. |
| `timeouts` | `agent_startup_seconds` | `300` | De `1` a `86400`. El tiempo máximo de inicio de un agente. |
| `limits` | `max_connections_per_user` | `32` | `0` para no aplicar ningún límite, o al menos `4`. |
| `limits` | `max_workers_per_user` | `64` | `0` para no aplicar ningún límite. |
| `max_message_size_bytes` | | `16777216` (16 MiB) | De `65519` a `67108864` (64 MiB). Se aplica después de un reinicio. |
| `queue_budget` | `relay_bytes` | `0` | `0` para el valor automático, o de 4 MiB a 8 GiB. Se aplica después de un reinicio. |
| `queue_budget` | `worker_bytes` | `0` | `0` para el valor automático, o de 4 MiB a 8 GiB. Se aplica después de un reinicio. |
| `queue_budget` | `userevents_bytes` | `0` | `0` para el valor automático, o de unos 32 MiB a 8 GiB. Se aplica después de un reinicio. |

`agent_startup_seconds` se aplica únicamente al Worker de `solo` y `dev`, a partir del siguiente inicio de ese Worker. Un Worker independiente usa su propia opción `agent_startup_timeout`.

La sección [Límites por usuario](/docs/self-hosting/configuration/#limits-for-each-user) explica qué es una conexión.

### Memoria para conexiones lentas {#memory-for-slow-connections}

El Hub mantiene datos en la memoria mientras un cliente los lee con lentitud. El ajuste `queue_budget` asigna a cada tipo de conexión su propia cantidad de memoria, para que un tipo no pueda bloquear a otro. Con el valor `0`, la cantidad es una parte de la memoria que puede usar el Hub:

| Campo | Conexiones | Parte con `0` | Cuando la memoria está llena |
| --- | --- | --- | --- |
| `relay_bytes` | Aplicación web y aplicación de escritorio | 12,5 % | El Hub cierra el canal con más datos en espera. El cliente vuelve a abrirlo. |
| `worker_bytes` | Workers | 6,25 % | El Hub cierra el canal con más datos en espera. El cliente vuelve a abrirlo. |
| `userevents_bytes` | Actualizaciones en vivo de espacios de trabajo y pestañas | 6,25 % | El Hub cierra la conexión que no puede recibir la actualización. El cliente vuelve a conectarse y recibe el estado completo. |

Cada parte es de 8 GiB como máximo. Como memoria total, el Hub toma el valor de la variable `GOMEMLIMIT`. Si no está definida, toma el límite de su contenedor y, si no hay ninguno, la memoria de la máquina. En cada inicio, escribe las cantidades en su log.

Cambie un valor solo cuando una [métrica](#outbound-queue-pool-metrics) le dé un motivo:

- **`leapmux_sendq_pool_overcommits_total` aumenta de forma constante:** Hay demasiadas conexiones para la memoria. Aumente el valor de ese pool.
- **`leapmux_sendq_lane_sheds_total` aumenta de forma constante:** Un programa produce salida más rápido de lo que un cliente puede leerla, por ejemplo, una terminal que imprime un archivo grande. Asignar más memoria ayuda solo durante poco tiempo.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

Una cuenta con una gran cantidad de espacios de trabajo y pestañas puede tener un estado demasiado grande para enviarlo. El límite es de 16 MiB, y ningún ajuste lo cambia. Si el estado supera ese límite, el Hub rechaza la conexión. Cierre pestañas y elimine espacios de trabajo de esa cuenta.

### Límites de frecuencia {#rate-limits}

Cambie un límite de frecuencia con `leapmux admin rate-limit set <operation>`, por ejemplo, `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`.

| Clave del ajuste | Qué contabiliza | Por cada | Valor predeterminado |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | Inicios de sesión con una contraseña incorrecta | Dirección del cliente | 10 en 15 minutos |
| `rate_limit.elevation` | Intentos fallidos de verificar su identidad antes de un cambio sensible | Usuario | 5 en 15 minutos |
| `rate_limit.email_change` | Solicitudes que envían un correo electrónico a una dirección nueva | Usuario | 6 en 15 minutos |
| `rate_limit.oauth_anonymous` | Solicitudes a los endpoints de OAuth sin un inicio de sesión | Dirección del cliente | 600 en 10 minutos |
| `rate_limit.solo_password_setup` | Intentos de definir la primera contraseña (únicamente en `solo`) | Dirección del cliente | 10 en 15 minutos |

Cada uno de estos ajustes tiene los campos `enabled` (`true` o `false`), `max_attempts` (de `1` a `1000`) y `window_seconds` (de `60` a `86400`). Una contraseña correcta restablece a cero el contador de `rate_limit.login_anonymous`.

Detrás de un proxy, todos los usuarios tienen la dirección del proxy hasta que usted defina `trusted_proxy_ranges`. Mientras tanto, comparten un único límite.

### Ajustes del captcha {#captcha-settings}

Un captcha protege el inicio de sesión, el registro de usuarios y la recuperación de cuentas frente a los scripts. Cámbielo con [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) o en **Preferences → Administration**.

| Clave del ajuste | Campo | Valor predeterminado | Reglas |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3` o `turnstile`. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT` o `ARGON2ID`. |
| `captcha.altcha` | `cost` | `10000` | `1000000` como máximo. Los límites dependen del algoritmo. |
| `captcha.altcha` | `memory_cost` | `0` | Solo para `SCRYPT` y `ARGON2ID`. |
| `captcha.altcha` | `parallelism` | `0` | `8` como máximo. Solo para `SCRYPT` y `ARGON2ID`. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | De `60` a `86400`. |
| `captcha.altcha` | `hmac_key` | *(vacío)* | Un secreto. El propio Hub crea esta clave y firma con ella cada captcha, así que no la defina. |
| `captcha.recaptcha_v3` | `site_key` | *(vacío)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(vacío)* | Un secreto. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | Más de `0`, y `1` como máximo. |
| `captcha.turnstile` | `site_key` | *(vacío)* | |
| `captcha.turnstile` | `secret_key` | *(vacío)* | Un secreto. |

- **ALTCHA** forma parte de LeapMux y no se comunica con ningún otro servidor. Necesita una página con HTTPS. Por eso, el Hub lo usa solo cuando `public_url` es una dirección HTTPS a la que pueden acceder otras máquinas, o cuando `public_url` está vacío y `secure_cookies` es `true`. En todos los demás casos, el Hub acepta el inicio de sesión sin captcha y escribe una advertencia en su log.
- **reCAPTCHA v3 y Turnstile** no se pueden seleccionar hasta que tengan una clave de sitio y un secreto. El Hub consulta a Google o Cloudflare en cada intento, antes de aplicar el límite de frecuencia. Por lo tanto, un script con muchos intentos puede agotar la cuota que usted tiene allí.

## Configuración del Worker {#worker-configuration}

Las tres primeras columnas se aplican a un Worker independiente (`leapmux daemon worker`). La columna “En los modos solo y dev” indica si el [Worker de `solo` y `dev`](#the-worker-of-solo-and-dev) admite la misma opción, o qué se usa en su lugar.

La dirección del Hub no es una opción. El comando `leapmux daemon worker register` la guarda. Consulte [Direcciones para `--hub`](/docs/self-hosting/managing-workers/#addresses-for---hub).

### Opciones del Worker {#worker-options}

| Clave de configuración | Opción de la CLI | Valor predeterminado | En los modos solo y dev | Significado |
| --- | --- | --- | --- | --- |
| `name` | `--name` | El nombre de host | No | El nombre en la lista **Workers**, hasta que el Worker tenga un nombre guardado. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | Opción del servidor | El directorio de las credenciales, la base de datos y los archivos de bloqueo. |
| `log_level` | `--log-level` | `info` | Opción del servidor | `debug`, `info`, `warn` o `error`. |
| `use_login_shell` | `--use-login-shell` | `true` | Sí | Inicia cada agente en su shell de inicio de sesión, para que reciba el entorno de ese shell. |
| `ssh_enabled` | `--ssh-enabled` | `true` | Siempre activado | Permite que los usuarios se conecten a otras máquinas [a través de este Worker con SSH](/docs/self-hosting/managing-workers/#control-ssh-connections). |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | Sí | El modo del [cifrado de extremo a extremo](/docs/security/cryptography/). Solo existe un modo. |

`register --name` y un cambio de nombre en la aplicación guardan un nombre. A partir de entonces, el Worker ignora `name`, `--name` y `LEAPMUX_WORKER_NAME`.

### Opciones del navegador {#browser-options}

Estas opciones controlan el navegador de las pestañas de navegador. La página [Navegador en un Worker](/docs/self-hosting/worker-browser/) las explica.

| Clave de configuración | Opción de la CLI | Valor predeterminado | En los modos solo y dev | Significado |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | Sí | Permite las pestañas de navegador en este Worker. |
| `browser_executable` | `--browser-executable` | *(vacío)* | Sí | El navegador que se ejecuta. Sin un valor, el Worker ejecuta su propia copia de Chrome for Testing. |
| `browser_download` | `--browser-download` | `true` | Sí | Descarga Chrome for Testing cuando el Worker aún no tiene una copia. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | Sí, pero no `0` | Detiene el navegador cuando nadie usa una pestaña de navegador durante este tiempo. `0` significa el valor predeterminado. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | Sí | El número máximo de pestañas de navegador. Una pestaña cuenta desde su primer uso después de un inicio del Worker hasta que se cierra, aunque su navegador se haya detenido. `0` significa 16. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | Sí | Ejecuta el navegador sin su sandbox. En ese caso, una página maliciosa puede ejecutar comandos con la cuenta del Worker. |
| `browser_window` | `--browser-window` | `auto` | Sí | Ofrece una ventana para cada página en la pantalla de un Mac: `auto`, `on` u `off`. `auto` significa `on` en `solo` y `dev`, y `off` para un Worker independiente. |

### Opciones de tiempos de espera y límites {#timeout-and-limit-options}

| Clave de configuración | Opción de la CLI | Valor predeterminado | En los modos solo y dev | Significado |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Ajuste del Hub `timeouts` | El tiempo máximo de inicio de un agente. `0` significa el valor predeterminado. |
| `api_timeout` | `--api-timeout` | `10s` | Ajuste del Hub `timeouts` | El tiempo máximo de espera de la respuesta de un agente a una solicitud. `0` significa el valor predeterminado. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | Sí | Cuántos agentes se inician a la vez después de un reinicio del Worker. `0` significa 4, o el número de CPU cuando es menor. |
| `max_message_size` | `--max-message-size` | `0` | Ajuste del Hub `max_message_size_bytes` | El tamaño máximo de un mensaje en bytes, de `65519` a `67108864`. `0` significa 16 MiB. Se aplica el valor más bajo entre el del Hub y el del Worker. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | Sí | Cuántos mensajes grandes puede recibir por partes un canal a la vez. `0` significa 4. El Hub envía solo uno a la vez, por lo que no necesita cambiarlo. |

### Opciones de SQLite del Worker {#worker-sqlite-options}

Un Worker guarda las conversaciones y la salida de las terminales en `<data_dir>/worker.db`. En `solo` y `dev`, tanto el Hub como su Worker usan las opciones `storage.sqlite.*`.

| Clave de configuración | Opción de la CLI | Valor predeterminado | En los modos solo y dev | Significado |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | El número máximo de conexiones abiertas a la base de datos. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | La caché de páginas de SQLite. Un valor positivo es un número de páginas. Un valor negativo está en KiB, de modo que `-65536` son 64 MiB. `0` significa el valor predeterminado de SQLite. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | La E/S mapeada en memoria de SQLite, en bytes. `0` la desactiva. |

## Backends de almacenamiento {#storage-backends}

Estas opciones seleccionan y ajustan la base de datos del Hub. La sección [Elegir una base de datos](/docs/self-hosting/configuration/#choose-a-database) compara los backends.

- **En `hub`:** Cada clave tiene una opción de la CLI. Sustituya cada punto y cada guion bajo por un guion: `storage.postgres.max_conns` es `--storage-postgres-max-conns`.
- **En `solo` y `dev`:** Solo existen `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size` y `--storage-sqlite-mmap-size`. Defina todas las demás claves en el archivo de configuración.
- **Variables de entorno:** ninguna. LeapMux ignora una variable como `LEAPMUX_HUB_STORAGE_TYPE`.

### Backend {#backend}

| Clave de configuración | Opción de la CLI | Valor predeterminado | Significado |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb` o `tidb`. |

### SQLite (predeterminado) {#sqlite-default}

| Clave de configuración | Opción de la CLI | Valor predeterminado | Significado |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | El archivo de la base de datos. Use una ruta absoluta. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | El número máximo de conexiones abiertas. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | La caché de páginas. Un valor positivo es un número de páginas, y un valor negativo está en KiB. `0` significa el valor predeterminado de SQLite, unos 2 MiB. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | La E/S mapeada en memoria, en bytes. `0` la desactiva. |

Mientras el Hub está en ejecución, los archivos `hub.db-wal` y `hub.db-shm`, situados junto a la base de datos, forman parte de ella. Consulte [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) antes de copiar una base de datos.

### PostgreSQL, CockroachDB y YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

En las claves y en las opciones de la CLI, `<name>` es `postgres`, `cockroachdb` o `yugabytedb`.

| Clave de configuración (`storage.<name>.*`) | Valor predeterminado | Significado |
| --- | --- | --- |
| `dsn` | *(obligatorio)* | La dirección de la base de datos, como `postgres://user:pass@host:5432/db?sslmode=require`. |
| `max_conns` | `25` | El número máximo de conexiones abiertas. |
| `min_conns` | `5` | El número de conexiones que permanecen abiertas sin uso. |
| `conn_max_lifetime` | `1h` | La duración máxima de una conexión. |
| `max_conn_idle_time` | `5m` | El tiempo máximo que una conexión permanece abierta sin uso. |
| `health_check_period` | `30s` | El tiempo entre dos comprobaciones de las conexiones. |

Para las tres duraciones, `0` significa el valor predeterminado del controlador de la base de datos.

### MySQL y TiDB {#mysql-and-tidb}

En las claves y en las opciones de la CLI, `<name>` es `mysql` o `tidb`.

| Clave de configuración (`storage.<name>.*`) | Valor predeterminado | Significado |
| --- | --- | --- |
| `dsn` | *(obligatorio)* | La dirección de la base de datos, como `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`. |
| `max_conns` | `25` | El número máximo de conexiones abiertas. |
| `max_idle_conns` | `5` | El número máximo de conexiones que permanecen abiertas sin uso. |
| `conn_max_lifetime` | `1h` | La duración máxima de una conexión. |
| `conn_max_idle_time` | `5m` | El tiempo máximo que una conexión permanece abierta sin uso. |

Para las dos duraciones, `0` significa el valor predeterminado del controlador de la base de datos. El propio LeapMux define `parseTime` y la zona horaria UTC, así que no los incluya en la dirección.

**TiDB** ignora las restricciones `CHECK` y las claves foráneas hasta que las variables globales `tidb_enable_check_constraint` y `tidb_enable_foreign_key` tengan el valor `ON`. El Hub activa ambas al conectarse, para lo que necesita el privilegio `SYSTEM_VARIABLES_ADMIN`. Sin este privilegio, el Hub se inicia, pero escribe el error `TiDB does not enforce part of the schema` en su log. En ese caso, defina usted mismo ambas variables en el servidor.

## Endpoints de comprobación de estado {#health-endpoints}

El Hub responde a las solicitudes `GET` y `HEAD` a estas rutas sin necesidad de iniciar sesión.

| Ruta | Respuesta | Uso |
| --- | --- | --- |
| `/livez` | `200` mientras el proceso está en ejecución, incluso durante el inicio y el apagado. | Una sonda de actividad (liveness probe) |
| `/readyz` | `200` cuando el Hub puede atender a los usuarios. `503` durante el inicio, durante el apagado y cuando la base de datos no responde en 2 segundos. | Una sonda de preparación (readiness probe), un balanceador de carga o una comprobación de disponibilidad |
| `/version` | La versión y la compilación del Hub, en formato JSON. | Una comprobación después de una actualización |

Los [ejemplos de proxy](/docs/self-hosting/reverse-proxy/) también exponen estas rutas a internet. Estas rutas muestran solo el estado y la versión del Hub.

## Métricas de Prometheus {#prometheus-metrics}

El Hub publica sus métricas en `/metrics`. Esta ruta no requiere iniciar sesión y no se puede desactivar. Léala en la máquina del Hub desde `http://127.0.0.1:4327/metrics` y bloquéela en su [proxy inverso](/docs/self-hosting/reverse-proxy/). Un Worker independiente no publica métricas.

### Métricas de HTTP y RPC {#http-and-rpc-metrics}

| Métrica | Tipo | Etiquetas | Significado |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | Contador | `method`, `path`, `status` | Total de solicitudes HTTP atendidas. |
| `leapmux_http_request_duration_seconds` | Histograma | `method`, `path` | La duración de una solicitud HTTP. |
| `leapmux_rpc_requests_total` | Contador | `service`, `method`, `code` | Total de llamadas a la API atendidas. |
| `leapmux_rpc_request_duration_seconds` | Histograma | `service`, `method` | La duración de una llamada a la API. |

La etiqueta `path` contiene la ruta real solo para las llamadas a la API (`/leapmux.v1.…`), `/metrics`, `/livez` y `/readyz`. Para cualquier otra ruta, como `/ws/channel` o un archivo de la aplicación web, es `/static`.

### Métricas de ejecución y actividad de WebSocket {#runtime-and-websocket-activity-metrics}

| Métrica | Tipo | Etiquetas | Significado |
| --- | --- | --- | --- |
| `leapmux_active_workers` | Gauge | — | Los Workers conectados en este momento. |
| `leapmux_captcha_verifications_total` | Contador | `provider`, `result` | Los captchas comprobados. `provider` es `unknown` cuando el Hub no pudo leer sus ajustes. |
| `leapmux_active_agents` | Gauge | — | Siempre 0 en esta versión. |
| `leapmux_active_terminals` | Gauge | — | Siempre 0 en esta versión. |
| `leapmux_ws_connections_active` | Gauge | — | Siempre 0 en esta versión. Use `leapmux_sendq_pool_members`. |
| `leapmux_ws_messages_total` | Contador | — | Siempre 0 en esta versión. |

### Métricas de sincronización de eventos de usuario {#user-event-sync-metrics}

Cada ventana abierta de la aplicación web tiene una conexión para los eventos de usuario. Por ella, el Hub envía primero una instantánea de la cuenta y, después, cada cambio.

| Métrica | Tipo | Etiquetas | Significado |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | Contador | `mode`, `reason` | Los intentos de abrir una conexión de este tipo. |
| `leapmux_userevents_subscribe_duration_seconds` | Histograma | `mode` | El tiempo necesario para crear la instantánea. |
| `leapmux_userevents_frames_dropped_total` | Contador | `phase`, `bound` | Los mensajes que una conexión no pudo recibir. El Hub cierra esa conexión, y el cliente vuelve a conectarse. |

Las etiquetas tienen estos valores:

- **`mode` y `reason`:**
  - `initial` y `ok`: El Hub envió la instantánea.
  - `initial` y `error`: La instantánea falló.
  - `lightweight` y `no_state`: El cliente no solicitó ninguna instantánea.
  - `invalid` e `invalid`: El Hub rechazó el intento antes de crear una instantánea.
- **`phase`:** `bootstrap` para la instantánea, y `live` para un cambio posterior.
- **`bound`:** el límite que detuvo el mensaje:
  - `frames`: El cliente es demasiado lento.
  - `bytes`: La memoria compartida estaba llena en ese momento.
  - `capacity`: El mensaje es más grande que toda la memoria. Un valor válido de `userevents_bytes` lo evita.

### Métricas de los pools de colas de salida {#outbound-queue-pool-metrics}

El Hub guarda los datos de las conexiones lentas en tres pools. La etiqueta `pool` es `relay`, `worker` o `userevents`. Consulte [Memoria para conexiones lentas](#memory-for-slow-connections).

| Métrica | Tipo | Etiquetas | Significado |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | Gauge | `pool` | El tamaño del pool. |
| `leapmux_sendq_pool_used_bytes` | Gauge | `pool` | La memoria en uso. |
| `leapmux_sendq_pool_members` | Gauge | `pool` | Las conexiones que usan el pool. |
| `leapmux_sendq_pool_evictions_total` | Contador | `pool` | Las conexiones que el Hub cerró para liberar memoria. |
| `leapmux_sendq_pool_overcommits_total` | Contador | `pool` | Cuántas veces una conexión recibió su mínimo aunque el pool estaba lleno. Un aumento constante significa que el pool es demasiado pequeño. |
| `leapmux_sendq_lane_sheds_total` | Contador | `pool` | Los canales que el Hub cerró para liberar memoria mientras su conexión seguía abierta. El cliente vuelve a abrir el canal. |
| `leapmux_sendq_giveups_total` | Contador | `pool`, `reason` | Las conexiones que el Hub cerró porque su cola falló. |

`leapmux_sendq_giveups_total` tiene otros dos valores de etiqueta:

- **`reason`:** `stall`, `write_timeout` o `write_error` para una conexión lenta o interrumpida, `over_budget` para una conexión con demasiados datos en espera y `pool_pressure` para un pool lleno.
- **`pool="worker_client"`:** la cola del Worker en `solo` y `dev`, que se ejecuta en el proceso del Hub.

### Métricas de conexiones y admisiones rechazadas {#connection-and-admission-refusal-metrics}

| Métrica | Tipo | Etiquetas | Significado |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | Contador | `reason` | Las conexiones rechazadas: `too_many_connections` al alcanzar el límite del usuario, o `credential` por un inicio de sesión que caducó o se revocó. |
| `leapmux_worker_admissions_refused_total` | Contador | `stage` | Los Workers que superan `max_workers_per_user`: `register` durante el registro, o `connect` durante la conexión. |

## Páginas relacionadas {#related}

- [Configuración](/docs/self-hosting/configuration/): qué valor prevalece y cómo elegir las direcciones, una base de datos y los límites.
- [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/): los comandos que cambian los ajustes del Hub.
- [Referencia de la CLI](/docs/reference/cli-reference/): las variables del comando `leapmux` y la ubicación de todos los archivos.
