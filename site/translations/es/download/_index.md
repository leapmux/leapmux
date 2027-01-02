---
title: "Descargar LeapMux"
description: "Descargue LeapMux Desktop para macOS, Windows o Linux, o instale el comando leapmux con el script, Homebrew, un archivo comprimido o un contenedor."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## Instalar desde un archivo comprimido {#install-from-an-archive}

Un archivo comprimido contiene el comando `leapmux` para un solo sistema. Los archivos comprimidos para Linux y Windows también contienen `leapmux-computer-use`, que las pestañas de Computer necesitan. Mantenga ambos programas en una misma carpeta. En Windows, o cuando no pueda usar el script de instalación, use un archivo comprimido. Descargue de la lista anterior el archivo correspondiente a su sistema. En los comandos siguientes, sustituya `<version>`, `<os>` y `<arch>` por las partes del nombre del archivo.

{{< tabs >}}
{{< tab name="macOS y Linux" selected=true >}}
1. En la carpeta de la descarga, extraiga el archivo comprimido y vaya a la carpeta extraída:

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. Inicie LeapMux:

   ```sh
   ./leapmux up
   ```

3. Responda a las dos preguntas. Escriba `y` en la segunda, porque presionar solo Enter cancela el inicio.
4. Abra `http://127.0.0.1:4327` en su navegador y establezca una contraseña.

LeapMux se inicia siempre desde esta carpeta, así que consérvela. Para detener LeapMux, ejecute `./leapmux down`.
{{< /tab >}}
{{< tab name="Windows" >}}
1. En la carpeta de la descarga, extraiga el archivo comprimido y vaya a la carpeta extraída:

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. Inicie LeapMux:

   ```powershell
   .\leapmux.exe up
   ```

3. Responda a las dos preguntas. Escriba `y` en la segunda, porque presionar solo Enter cancela el inicio. LeapMux también pide la contraseña de su cuenta de Windows, porque Windows la necesita para iniciar LeapMux en segundo plano.
4. Abra `http://127.0.0.1:4327` en su navegador y establezca una contraseña.

LeapMux se inicia siempre desde esta carpeta, así que consérvela. Para detener LeapMux, ejecute `.\leapmux.exe down`.
{{< /tab >}}
{{< tab name="CLI de GitHub" >}}
En un equipo sin navegador, puede descargar el archivo comprimido con la CLI de GitHub. Primero, muestre la lista de versiones:

```sh
gh release list --repo leapmux/leapmux
```

Después, descargue el archivo comprimido de una versión. Sustituya `<tag>` por una etiqueta de la lista:

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

Para otro sistema, termine el patrón con `linux_arm64.tar.gz`, `darwin_arm64.tar.gz` o `windows_amd64.zip`.
{{< /tab >}}
{{< /tabs >}}

## Ejecutar en un contenedor {#run-in-a-container}

Este comando ejecuta LeapMux en un solo contenedor, únicamente para este equipo:

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

Abra `http://127.0.0.1:4327` y cree la cuenta de administrador. La primera persona que abre una instalación nueva obtiene esta cuenta, así que créela antes de permitir que se conecten otros equipos.

La imagen no contiene ningún agente de programación, por lo que LeapMux muestra “No agents available” (no hay agentes disponibles) hasta que usted añada uno. La página [Ejecutar en un contenedor](/docs/self-hosting/containers/) explica cómo hacerlo y trata las actualizaciones, el usuario del contenedor y un servidor para varias personas.

## Siguientes pasos {#next-steps}

- [Inicio rápido](/docs/getting-started/quick-start/): ejecute dos agentes en paralelo en unos cinco minutos.
- [Instalar LeapMux](/docs/getting-started/installation/): consulte los requisitos, el primer inicio y cómo actualizar y desinstalar LeapMux.
- [Agentes compatibles](/agents/): vea qué funciona con cada uno de los {{< agent-provider-count >}} agentes de programación.
