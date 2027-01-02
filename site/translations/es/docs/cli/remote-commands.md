---
title: "Ejecutar comandos en otra máquina"
description: "Ejecute un programa en otra máquina y obtenga su salida y su código de salida, copie archivos en ambos sentidos y use una máquina accesible solo por SSH."
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

Puede ejecutar un programa en cada una de sus máquinas desde un solo shell. Los comandos de esta página no necesitan ningún puerto abierto ni un inicio de sesión en la otra máquina, porque usan la misma conexión cifrada que la aplicación. Una máquina que ejecuta agentes por usted se llama Worker.

Los ejemplos usan un Worker con el nombre `build-box`. `leapmux worker list` muestra los nombres de sus Workers.

## Ejecutar un programa {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

La salida aparece mientras el programa se ejecuta. Cuando el programa finaliza, `leapmux worker exec` termina con el mismo código de salida, de modo que un script falla cuando fallan las pruebas.

- Escriba todas las opciones de `leapmux` antes de `--`. Todo lo que sigue es el programa con sus argumentos. Puede omitir el nombre del Worker para usar el Worker predeterminado.
- `--dir` acepta una ruta completa en el Worker, o una ruta que empiece por `~/` entre comillas para que el Worker la expanda (`--dir '~/app'`). Sin esta opción, el programa se inicia en la carpeta personal que usted tiene allí.
- `--timeout 20m` detiene el programa después de 20 minutos, y el comando termina con el código 6. Sin esta opción, no se aplica ningún límite. El valor máximo es de 24 horas.
- `--env NAME=value` define una variable, y `--stdin` envía su entrada estándar al programa.

LeapMux inicia el programa directamente, sin un shell. Para usar `&&`, una tubería o `*`, pase `--shell` (o `--shell=<shell>`) con una sola cadena de comando después de `--`. Cuando el Worker no encuentre un programa como `npm`, inicie directamente un shell de inicio de sesión como `bash -lc` para que lea el perfil de su cuenta:

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

Su propio shell procesa los signos `<` y `>` que están fuera de las comillas. Este comando envía el archivo local `data` al Worker y escribe el resultado en `data.gz` en su equipo:

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

El programa no tiene una terminal, por lo que no puede hacerle preguntas. Para un programa que necesita una terminal, abra un shell con `leapmux worker shell name:build-box` o una [pestaña de terminal](/docs/workspace/terminals/).

### Distinguir si falló el programa o la conexión {#tell-a-failed-program-from-a-failed-connection}

Un programa puede terminar con el mismo número que `leapmux` usa para sus propios errores. Por ejemplo, 7 también significa que el Worker no está disponible. Cuando un script deba conocer la diferencia, guarde un informe:

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

El archivo no debe existir de antemano. Después de la ejecución, contiene `data` con el código de salida del programa, o `error` con el motivo por el que LeapMux no pudo ejecutarlo.

Con `--json`, el comando muestra registros. La salida del programa está en base64, y `.data.exit_code` del último registro contiene el código de salida. En ese caso, el propio comando termina con el código 1 para todo programa que haya fallado.

## Copiar archivos {#copy-files}

Primero se indica el origen y después el destino exacto. La ruta en el Worker debe ser una ruta completa:

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| Opción | Qué hace |
| --- | --- |
| `-r` | Copia una carpeta. El destino no debe existir. |
| `--mkdir` | Crea las carpetas superiores que faltan en la ruta de destino |
| `--overwrite` | Sustituye un archivo existente. Sin esta opción, el comando termina con el código 5. |
| `--dry-run` | Comprueba ambas rutas y no copia nada. Lee el origen completo para determinar su tamaño. |

- Una copia puede contener como máximo 2 GiB y 100 000 archivos y carpetas. Ambas máquinas necesitan espacio libre para una copia temporal.
- LeapMux no copia enlaces simbólicos. Si una carpeta contiene uno, el comando falla.
- Use `-` en lugar de la ruta local para leer de la entrada estándar o escribir en la salida estándar.
- Una copia que tarda más de unos segundos muestra su progreso en la salida de error estándar. Pase `-q` para suprimirlo.

Para copiar código fuente, `git push` y `git fetch` suelen ser más sencillos.

## Usar una máquina por SSH {#use-a-machine-over-ssh}

Si puede acceder a una máquina con `ssh`, puede usarla en los mismos comandos, aunque LeapMux nunca se haya ejecutado en ella. Sustituya `gpu-box` por un host de su configuración SSH o por `user@host`:

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

La primera vez, LeapMux copia su propio programa en la máquina. La página [Añadir una máquina por SSH](/docs/machines/ssh-hosts/) explica qué sistemas funcionan.

- Un comando que acepta `--worker` también acepta `--worker ssh:gpu-box`.
- Para usar la máquina en cada comando, defina `LEAPMUX_SSH=gpu-box` o ejecute `leapmux context use --ssh gpu-box`. Si el comando incluye `--worker`, esta opción tiene prioridad.
- En un script, SSH no puede preguntarle por una clave de host desconocida. Compruebe la clave y guárdela una vez: `leapmux ssh trust gpu-box`. Con `--yes`, el comando no pregunta.
- Si su Hub requiere iniciar sesión, es posible que LeapMux le pida que [demuestre su identidad](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) en la primera conexión de una máquina. Un script no puede hacerlo por usted, así que conecte la máquina una vez antes de ejecutar el script.

### Dónde se inicia la conexión SSH {#where-the-ssh-connection-starts}

| Su situación | Quién ejecuta `ssh` |
| --- | --- |
| Uno de sus Workers puede ejecutar `ssh`, por ejemplo, su propio equipo en modo Solo | Ese Worker. Si tiene varios, seleccione uno con `--via-worker`. |
| Usa un Hub, pero ningún Worker de ese tipo está en línea | El equipo donde escribe el comando, hasta que el comando termine |
| No usa ningún Hub | El equipo donde escribe el comando, hasta que el comando termine |
| Está en una pestaña de LeapMux | El comando no inicia ninguna conexión. Puede usar solo las máquinas que ya están conectadas. |

Cuando el equipo donde escribe el comando ejecuta `ssh`, cada comando vuelve a conectarse. Para mantener la máquina conectada, ejecute `leapmux ssh bridge gpu-box` en otra ventana de terminal. Si la propia máquina puede acceder al Hub, `leapmux ssh connect gpu-box` la conecta sin necesidad de una ventana abierta.

### Sin un Hub {#without-a-hub}

Aunque nunca haya iniciado sesión en un Hub y LeapMux no se ejecute en su equipo, `--ssh` funciona. El comando inicia un LeapMux temporal y privado solo para esta ejecución. Al final, elimina todo lo que puso en la otra máquina, excepto el programa de LeapMux.

Estos comandos funcionan en este caso:

- `worker exec`, `worker shell`, `worker ping` y `worker info`
- `file list`, `read`, `search`, `put` y `get`
- `git` y `worktree`, excepto las instantáneas y sus comprobaciones
- `tunnel`, `usage`, `terminal shells` y `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers` y `agent sessions`

Otros comandos, como `tree`, `workspace`, `tab` o `agent open` sin `--wait`, necesitan un LeapMux que siga en ejecución. Inícielo antes con `leapmux up`.

## Si algo sale mal {#if-something-goes-wrong}

- **La conexión se interrumpe durante `worker exec`:** El Worker detiene el programa de inmediato y usted no sabe si el programa terminó. Examine la máquina antes de volver a ejecutar un comando que cambie algo.
- **Un programa sigue en ejecución después de terminar el comando o después de `Ctrl+C`:** LeapMux detiene el programa y los programas que este inició. En macOS y Linux, un programa que se desvincula por sí mismo, como un servicio en segundo plano, puede seguir en ejecución. No inicie servicios de esta manera.
- **Una copia termina sin un resultado:** Examine el destino antes de repetir el comando.
- **`--ssh` falla porque su Hub no responde:** Una vez que usted inicia sesión, el comando siempre usa ese Hub. Para trabajar [sin un Hub](#without-a-hub) en un solo comando, asigne a `LEAPMUX_CONTROL_CONFIG_DIR` una carpeta nueva y vacía.
- **SSH no conoce la clave de la máquina o la clave cambió:** Consulte [Añadir una máquina por SSH](/docs/machines/ssh-hosts/).

## Páginas relacionadas {#related}

- [Verificar el trabajo en paralelo antes de fusionarlo](/docs/guides/verify-parallel-work/): ejecute sus pruebas sobre un cambio combinado en otra máquina.
- [Acceder a un servicio de otra máquina](/docs/machines/tunnels/): use un puerto de una máquina remota.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec) y [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): todas las opciones.
