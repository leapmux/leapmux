---
title: "Baixar o LeapMux"
description: "Baixe o LeapMux Desktop para macOS, Windows ou Linux, ou instale o comando leapmux via script de instalação, Homebrew, arquivo compactado ou contêiner."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## Instalar a partir de um arquivo compactado {#install-from-an-archive}

Um arquivo compactado contém o comando `leapmux` para um único sistema. Os arquivos compactados para Linux e Windows também contêm o `leapmux-computer-use`, de que as abas de Computer precisam. Mantenha os dois programas em uma mesma pasta. Use um arquivo compactado no Windows ou quando você não puder usar o script de instalação. Na lista acima, baixe o arquivo correspondente ao seu sistema. Nos comandos abaixo, substitua `<version>`, `<os>` e `<arch>` pelas partes do nome do arquivo.

{{< tabs >}}
{{< tab name="macOS e Linux" selected=true >}}
1. Na pasta do download, extraia o arquivo compactado e entre na pasta extraída:

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. Inicie o LeapMux:

   ```sh
   ./leapmux up
   ```

3. Responda às duas perguntas. Digite `y` na segunda, porque pressionar apenas Enter cancela a inicialização.
4. Abra `http://127.0.0.1:4327` no seu navegador e defina uma senha.

O LeapMux é sempre iniciado a partir desta pasta, portanto não a exclua. Para parar o LeapMux, rode `./leapmux down`.
{{< /tab >}}
{{< tab name="Windows" >}}
1. Na pasta do download, extraia o arquivo compactado e entre na pasta extraída:

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. Inicie o LeapMux:

   ```powershell
   .\leapmux.exe up
   ```

3. Responda às duas perguntas. Digite `y` na segunda, porque pressionar apenas Enter cancela a inicialização. O LeapMux também pede a senha da sua conta do Windows, porque o Windows precisa dela para iniciar o LeapMux em segundo plano.
4. Abra `http://127.0.0.1:4327` no seu navegador e defina uma senha.

O LeapMux é sempre iniciado a partir desta pasta, portanto não a exclua. Para parar o LeapMux, rode `.\leapmux.exe down`.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
Em um computador sem navegador, você pode baixar o arquivo compactado com a GitHub CLI. Primeiro, liste as versões:

```sh
gh release list --repo leapmux/leapmux
```

Depois, baixe o arquivo compactado de uma versão. Substitua `<tag>` por uma tag da lista:

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

Para outro sistema, substitua o final do padrão por `linux_arm64.tar.gz`, `darwin_arm64.tar.gz` ou `windows_amd64.zip`.
{{< /tab >}}
{{< /tabs >}}

## Rodar em um contêiner {#run-in-a-container}

Este comando roda o LeapMux em um único contêiner, apenas para este computador:

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

Abra `http://127.0.0.1:4327` e crie a conta de administrador. A primeira pessoa que abre uma nova instalação recebe essa conta, portanto crie-a antes de permitir que outros computadores se conectem.

A imagem não contém nenhum agente de programação, portanto o LeapMux mostra “No agents available” (nenhum agente disponível) até que você adicione um. A página [Rodar em um contêiner](/docs/self-hosting/containers/) explica como fazer isso e trata de atualizações, do usuário do contêiner e de um servidor para uma equipe.

## Próximos passos {#next-steps}

- [Início rápido](/docs/getting-started/quick-start/): rode dois agentes lado a lado em cerca de cinco minutos.
- [Instalar o LeapMux](/docs/getting-started/installation/): veja os requisitos e como abrir o LeapMux pela primeira vez, atualizá-lo e removê-lo.
- [Agentes compatíveis](/agents/): veja o que funciona com cada um dos {{< agent-provider-count >}} agentes de programação.
