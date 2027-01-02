---
title: "Actualizar, hacer copias de seguridad y desinstalar"
description: "Haga y restaure copias de seguridad de un Hub y sus Workers, instale una versión nueva en el orden correcto, vuelva a la anterior o elimine una instancia."
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

Esta página muestra cómo guardar los datos de un Hub, cómo instalar una versión nueva y cómo desinstalar LeapMux de un servidor. Para LeapMux en su propio equipo, consulte [Actualizar](/docs/getting-started/installation/#update) y [Desinstalar](/docs/getting-started/installation/#remove) en la página de instalación.

Los ejemplos usan un Hub que se ejecuta como [servicio](/docs/self-hosting/services/) con los directorios predeterminados y SQLite. Inicie sesión en el servidor con la cuenta que ejecuta el Hub, no como `root`. Para Docker, consulte [la sección sobre contenedores](#containers).

Si esta cuenta no puede usar `sudo`, como ocurre después de seguir la guía [Alojar un Hub en su servidor](/docs/guides/host-a-hub/), ejecute con otra cuenta cada comando `sudo` de esta página. Con esa cuenta, ejecute también `sudo reboot` en lugar de `leapmux daemon hub start` y `leapmux daemon hub restart`. Así, el Hub [se inicia con el servidor](/docs/self-hosting/services/#everyday-commands).

## Hacer una copia de seguridad de un Hub {#back-up-a-hub}

La copia de seguridad de un Hub tiene dos partes, y una es inútil sin la otra:

- **La base de datos** contiene las cuentas, los espacios de trabajo y los ajustes.
- **`encryption.key`** es la clave que descifra la base de datos. El Hub no se inicia sin ella.

Puede hacer la copia de seguridad mientras el Hub está en ejecución. El programa de línea de comandos de SQLite escribe una copia completa de una base de datos en uso. Instálelo primero, por ejemplo con `sudo apt install sqlite3`.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

Cifre el directorio y guárdelo en otra máquina. Quien tenga ambos archivos puede leer todo lo que cifra el Hub.

{{< callout type="warning" >}}
No copie `hub.db` con `cp` mientras el Hub está en ejecución. [SQLite todavía puede tener cambios en otros archivos](https://www.sqlite.org/howtocorrupt.html), y la copia puede quedar dañada. Use el comando anterior, o detenga antes el Hub.
{{< /callout >}}

- **PostgreSQL o MySQL:** Use la herramienta de la base de datos, como `pg_dump` o `mysqldump`, y copie `encryption.key` al mismo tiempo.
- **Otro directorio de datos o `encryption_key_path`:** Use las rutas de su archivo de configuración. `leapmux recover db path --config <file>` muestra la ruta de la base de datos SQLite.
- **El archivo de configuración:** Copie también `~/.config/leapmux/hub/hub.yaml`, si tiene uno.
- **`leapmux up` y el modo `dev`:** Los archivos están en `~/.local/share/leapmux/solo/hub/` y `~/.local/share/leapmux/dev/hub/`.

## Hacer una copia de seguridad de un Worker {#back-up-a-worker}

El Hub no tiene las conversaciones de sus agentes. Están en cada Worker, en `~/.local/share/leapmux/worker/`:

| Archivo | Sin una copia de seguridad |
| --- | --- |
| `credentials.json` | Debe [volver a registrar la máquina](/docs/machines/outbound-worker/), y se convierte en un Worker nuevo |
| `worker.db` | Se pierden las conversaciones, la salida de las terminales y los hosts SSH guardados. Si la cuenta no tiene ninguna otra máquina, se pierden también los títulos de sus espacios de trabajo y su memoria compartida. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

Proteja ambos archivos. `credentials.json` permite actuar como este Worker, y `worker.db` no está cifrado. Sus repositorios y los inicios de sesión de sus agentes no están en esta copia de seguridad.

En macOS, puede omitir `LeapMux Computer Use.app` en la copia de seguridad de un Worker. Al iniciar la aplicación complementaria, el Worker la copia desde LeapMux Desktop. Al eliminar el directorio de datos, se elimina la copia y se mantienen los [permisos de macOS](/docs/workspace/computer-setup/#permissions-for-macos).

Algunos Workers guardan estos archivos en otro directorio:

- **`leapmux up` y el modo `dev`:** `~/.local/share/leapmux/solo/worker/` y `~/.local/share/leapmux/dev/worker/`
- **Una máquina a la que LeapMux se conecta por SSH:** `~/.local/share/leapmux/ssh-worker/hubs/<id>/` en esa máquina

## Restaurar un Hub {#restore-a-hub}

Puede restaurar en el mismo servidor o en uno nuevo. En un servidor nuevo, primero [instale LeapMux y escriba el archivo de configuración](/docs/guides/host-a-hub/). No cree un administrador ni inicie el Hub.

1. En el mismo servidor, detenga el Hub y mueva los archivos antiguos a otro lugar. Así se retiran también `hub.db-wal` y `hub.db-shm`, que pertenecen a la base de datos antigua:

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. Copie los dos archivos de una misma copia de seguridad en el directorio de datos:

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Inicie el Hub:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. Inicie sesión. Si el Hub tiene la misma dirección que antes, sus Workers vuelven a conectarse automáticamente en pocos minutos.

La copia de seguridad de un Hub no contiene los títulos de los espacios de trabajo ni la [memoria compartida](/docs/workspace/shared-memory/). Los Workers tienen estos datos. Después de la restauración, los Workers se ponen al día entre sí a través del Hub, y usted no tiene que hacer nada. Si antes de eso dos máquinas modificaron la misma entrada, prevalece el cambio posterior. Un espacio de trabajo que alguien creó después de la copia de seguridad desaparece. Sus entradas permanecen en la memoria compartida, donde puede moverlas o eliminarlas.

Copie solo estos archivos, no el directorio de datos completo de otra cuenta. El directorio `lifecycle/` pertenece a la cuenta que lo creó, y otra cuenta no puede usarlo.

- **PostgreSQL o MySQL:** Cargue su volcado con la herramienta de la base de datos y restaure `encryption.key`.
- **Un Worker que registró después de la copia de seguridad:** El Hub restaurado no lo conoce, y lo rechaza con `HTTP 401`. [Elimine su registro antiguo y vuelva a registrarlo](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running`:** La copia de seguridad tiene menos de 30 segundos. Espere y vuelva a iniciar el Hub.

Para restaurar un Worker, deténgalo, mueva a otro lugar los archivos `worker.db*` antiguos, copie `credentials.json` y `worker.db` en su directorio de datos e inícielo. Nunca use el mismo `credentials.json` en dos máquinas. Otra máquina de la misma cuenta actualiza los títulos y la memoria compartida, así que mantenga una en línea. Sin otra máquina, se aplica el estado de la copia de seguridad.

## Actualizar {#upgrade}

{{< callout type="warning" >}}
Haga primero una copia de seguridad del Hub y de los Workers, y conserve el programa antiguo. Mientras LeapMux siga en versión preliminar, una versión nueva puede cambiar la estructura de la base de datos sin convertir los datos existentes. En ese caso, el programa antiguo y la copia de seguridad son la única forma de volver atrás.
{{< /callout >}}

LeapMux no garantiza que versiones distintas funcionen juntas. Actualice primero el Hub y después todos sus Workers, sin dejar pasar mucho tiempo. Un reinicio del Hub no detiene sus agentes. Un reinicio de un Worker detiene los agentes y shells de esa máquina. Los agentes vuelven a iniciarse después, pero un turno interrumpido por el reinicio no continúa.

Siga estos pasos en el servidor del Hub, y después en cada Worker con `worker` en lugar de `hub`:

1. Haga la copia de seguridad, como se muestra más arriba.
2. Conserve una copia del programa antiguo:

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. Instale la versión nueva del mismo modo que antes. Con el script de instalación y el directorio `/usr/local/bin`:

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. Reinicie el servicio. LeapMux actualiza su base de datos durante el inicio:

   ```bash
   leapmux daemon hub restart
   ```

   Si la cuenta no puede usar `sudo`, ejecute en su lugar `sudo reboot` con otra cuenta.

5. En el caso del Hub, compruebe las versiones. `cli` es el programa de esta máquina, y `hub` es el Hub en ejecución:

   ```bash
   leapmux version --hub https://hub.example.com
   ```

Después, recargue las ventanas del navegador que estén abiertas. En la sección **Workers**, una marca señala cada máquina cuya versión es distinta de la del Hub.

### Cuando el programa tiene una ruta nueva {#when-the-program-has-a-new-path}

El servicio recuerda la ruta completa del programa. Con el script de instalación y con Homebrew, esta ruta no cambia, y basta con un reinicio. La ruta cambia cuando extrae la versión nueva en otro directorio.

`start`, `restart` y `leapmux up` comparan el programa guardado con el que usted ejecuta:

- **El programa guardado ya no existe:** LeapMux lo indica, muestra el servicio modificado y pide confirmación. Escriba `y`. A partir de entonces, el servicio ejecuta el programa que usted usó para este comando. Un arranque al iniciar sesión o con el sistema no puede hacer este cambio, así que ejecute `restart` inmediatamente después de la actualización.
- **El programa guardado todavía existe:** El servicio lo mantiene, para que una versión de prueba nunca sustituya a la de su servicio. LeapMux muestra ambas rutas y el comando para cambiar de programa.

Para cambiar de programa, detenga el servicio y ejecute `enable` y `start` con el programa nuevo. Por ejemplo, si la versión nueva está en `/opt/leapmux-new`:

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### Otras máquinas {#other-machines}

- **Máquinas conectadas por SSH:** Abra el menú de la máquina en la sección **Workers**. Consulte [Sus máquinas (Workers)](/docs/machines/workers/).
- **LeapMux Desktop:** Instale la versión nueva de la aplicación. Consulte [Instalar LeapMux](/docs/getting-started/installation/).

## Volver a la versión anterior {#go-back-to-the-old-version}

Si la versión nueva no funciona, restaure el programa antiguo y la copia de seguridad:

1. Detenga el servicio con `leapmux daemon hub stop`.
2. Restaure el programa antiguo:

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Con una cuenta distinta de la del Hub, escriba la ruta completa de la copia, por ejemplo `/home/leapmux/leapmux-old`.

3. [Restaure la copia de seguridad](#restore-a-hub), porque el programa antiguo puede fallar con una base de datos que una versión más reciente ya modificó. Se pierden todos los cambios posteriores a la copia de seguridad.

No cuente con poder descargar de nuevo la versión anterior: permanecen disponibles solo las tres versiones preliminares más recientes.

## Contenedores {#containers}

Una versión nueva requiere un contenedor nuevo. Un reinicio, incluso desde la aplicación, mantiene la imagen antigua. Los nombres son los de la página [Ejecutar en un contenedor](/docs/self-hosting/containers/).

Haga una copia de seguridad del Hub. Docker puede copiar archivos de un contenedor detenido. En el caso de un Worker, escriba `worker` en lugar de `hub` en la ruta y en el nombre:

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

Actualice con el mismo volumen:

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

El primer comando conserva la imagen antigua con el nombre `leapmux-old`, para que pueda volver a ella.

Después, vuelva a ejecutar el comando `docker run` del Hub con las mismas opciones. Con Compose, ejecute en su lugar `docker compose pull` y `docker compose up -d`. Para [una imagen propia](/docs/self-hosting/containers/#add-a-coding-agent), ejecute `docker build --pull -t my-leapmux .` en lugar de `docker pull`.

Para restaurar, copie los dos archivos en un volumen nuevo (en este ejemplo, `leapmux-restored`). Después, inicie el Hub con este volumen:

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## Desinstalar LeapMux de un servidor {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
El paso 4 elimina las cuentas, los espacios de trabajo, las claves y las conversaciones de esta instancia. Sin una copia de seguridad, esta acción no se puede deshacer.
{{< /callout >}}

1. Anote la ruta que aparece después de `Full log:`. La necesitará en el paso 4:

   ```bash
   leapmux daemon hub status
   ```

2. Detenga LeapMux:

   ```bash
   leapmux daemon hub stop
   ```

   En el caso de un Worker, use `worker` en lugar de `hub` en cada comando. Después de detenerlo, elimínelo también de su Hub con `leapmux daemon worker deregister`.

3. Elimine el servicio:

   ```bash
   leapmux daemon hub disable
   ```

   Un servicio que arranca con el sistema necesita `sudo` para este paso. Si la cuenta no tiene este permiso, ejecute primero `sudo usermod -aG sudo leapmux` con otra cuenta. Después, vuelva a iniciar sesión en el servidor con la cuenta del Hub, porque una sesión ya iniciada conserva sus permisos antiguos.

4. Elimine el directorio de datos y el directorio de estado. De forma predeterminada, son `~/.local/share/leapmux/<mode>` y `~/.local/state/leapmux/<mode>`. Si eligió otro directorio de datos, el directorio de estado es el que está por encima de `logs/` en la ruta del paso 1.
5. Cuando ninguna otra instancia los use, elimine los archivos de configuración de `~/.config/leapmux`, las descargas de `~/.cache/leapmux` y el programa: `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

En el caso de un contenedor, ejecute `docker rm -f leapmux-hub` y después `docker volume rm leapmux-hub` para eliminar los datos.

## Páginas relacionadas {#related}

- [Cifrado y datos](/docs/security/encryption-and-data/): qué contiene cada archivo y cómo cambiar la clave.
- [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/): LeapMux no se inicia después de una actualización.
- [Recuperar el acceso](/docs/self-hosting/recover/): nadie puede iniciar sesión.
