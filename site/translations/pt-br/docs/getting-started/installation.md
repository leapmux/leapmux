---
title: "Instalar o LeapMux"
description: "Instale o LeapMux Desktop ou o comando leapmux no macOS, no Windows e no Linux. Veja os requisitos e como abri-lo pela primeira vez, atualizá-lo e removê-lo."
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

Esta página apresenta todas as formas de instalar o LeapMux em um computador. Para instalá-lo e iniciar seus primeiros agentes imediatamente, siga as instruções da página [Início rápido](/docs/getting-started/quick-start/).

- **LeapMux Desktop:** um aplicativo com janela própria. Escolha-o para o computador em que você trabalha.
- **O comando `leapmux`:** O LeapMux roda em segundo plano, e você o usa em um navegador web. Escolha-o para um servidor ou para um computador em que os agentes precisam rodar sem um aplicativo aberto.

Os dois mostram a mesma interface. A página [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/) os compara.

## Requisitos {#requirements}

| Sistema | LeapMux Desktop | O comando `leapmux` |
| --- | --- | --- |
| macOS com Apple silicon | Sim | Sim |
| macOS com Intel | Não | Apenas [compilado a partir do código-fonte](#other-ways-to-install) |
| Windows em x64 | Sim | Sim |
| Linux em x64 ou ARM64 | Sim | Sim |

Você também precisa de:

- Pelo menos um [agente de programação compatível](/agents/), instalado e com o login feito no computador em que ele vai rodar. O LeapMux não instala nenhum agente. No Windows, instale o agente no próprio Windows, porque o LeapMux não encontra um agente que esteja apenas no WSL.
- Git, se você quiser dar a cada agente uma worktree própria.

## Instalar o LeapMux Desktop {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Baixe o arquivo `.dmg`](/download/#macos) e abra-o.
2. Arraste **LeapMux Desktop** para a pasta Aplicativos (Applications).

Como alternativa, com o [Homebrew](https://brew.sh/), rode este comando:

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Baixe o arquivo `.msi`](/download/#windows).
2. O instalador não tem assinatura de código. Para verificar o arquivo antes de rodá-lo, abra o PowerShell na pasta do download e calcule a soma de verificação SHA-256 dele:

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   O valor abaixo de `Hash` deve ser igual à soma de verificação da [página de download](/download/#windows). A diferença entre letras maiúsculas e minúsculas não importa.
3. Rode o arquivo. Ele instala o LeapMux para a sua conta, sem direitos de administrador. Se o Windows alertar sobre um fornecedor desconhecido, clique em “Mais informações” (More info) e depois em “Executar assim mesmo” (Run anyway).

O instalador também adiciona o comando `leapmux` ao seu `PATH`.
{{< /tab >}}

{{< tab name="Linux" >}}
O LeapMux Desktop precisa da versão 2.39 ou posterior da glibc, a biblioteca C do sistema. O Ubuntu 24.04, o Debian 13 e as versões posteriores atendem a esse requisito. Para ver a versão da glibc do seu sistema, rode `ldd --version`. Em um sistema mais antigo, [instale o comando `leapmux`](#install-the-leapmux-command) em vez do LeapMux Desktop e use o LeapMux no navegador. O comando não precisa da glibc.

Há dois pacotes, e você pode [baixar os dois](/download/#linux):

- **`.deb`, para Debian e Ubuntu:** Este pacote também instala o comando `leapmux`. Na pasta do download, rode:

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`, para outras distribuições:** um único arquivo, que roda sem instalação. Na pasta do download, rode:

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  Se o AppImage informar que não encontra o `fusermount`, adicione a opção `--appimage-extract-and-run` ao segundo comando.

O AppImage não contém o comando `leapmux`. Seus agentes funcionam, mas não podem iniciar outros agentes nem enviar mensagens a eles, e as [Agent Skills](/docs/cli/agent-skills/) não funcionam. Para ter esses recursos, [instale também o comando `leapmux`](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## Abrir o LeapMux Desktop pela primeira vez {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="Tela inicial do LeapMux Desktop com os cartões Solo e Distributed" caption="A tela inicial. A opção Solo roda tudo neste computador." >}}

Para começar neste computador, clique em **Solo**. No macOS, se o aplicativo solicitar acesso, [conceda Acesso Total ao Disco (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access) ao **LeapMux Desktop**. Você também pode ativar **Computer Use**. Clique em **Launch** para reiniciar o aplicativo uma vez.

Para usar o Hub da sua equipe, clique em **Distributed**. Digite o endereço em **Hub URL** e clique em **Connect**. Para mudar a sua escolha, clique em **Back** ou pressione `Escape`.

O LeapMux guarda a sua escolha. Para mudá-la depois, clique no botão **Menu**, no canto superior esquerdo, e selecione **Switch Mode…**.

No macOS, o aplicativo não instala o comando `leapmux` para o terminal do seu sistema. Para adicioná-lo, abra **Preferences → Developer Tools** e ative a opção **Terminal**. A página [Configurar as ferramentas de desenvolvedor](/docs/cli/developer-tools/) explica essas ferramentas.

## Instalar o comando `leapmux` {#install-the-leapmux-command}

No macOS e no Linux, o script de instalação baixa o programa, confere a soma de verificação SHA-256 e instala o `leapmux` e o nome curto `lmx` em `~/.local/bin`. No macOS, os dois comandos apontam para o mesmo executável dentro de `LeapMux Service.app` nessa pasta. Se o comando for um arquivo executável, a atualização o substituirá por um link. O aplicativo inclui o LeapMux Computer Use. No Linux, o instalador coloca o `leapmux-computer-use` ao lado dos comandos.

{{< install-command kind="install-script" >}}

Você pode [ler o script](/install.sh) antes de rodá-lo. Três variáveis alteram o que ele faz. Defina-as para o `sh`, como em `curl … | LEAPMUX_CHANNEL=prerelease sh`:

- `LEAPMUX_INSTALL_DIR` indica outra pasta para o programa.
- `LEAPMUX_CHANNEL` seleciona `stable` ou `prerelease`. Sem ela, o script instala a versão estável mais recente, ou o pré-lançamento mais recente enquanto não houver nenhuma versão estável.
- `LEAPMUX_VERSION` instala uma versão específica: um número de versão como `1.2.3` ou a tag de um pré-lançamento como `prerelease-20261222-083440`. Procure-a na [lista de versões](https://github.com/leapmux/leapmux/releases). Apenas os três pré-lançamentos mais recentes permanecem disponíveis. Não combine essa variável com `LEAPMUX_CHANNEL`.

Como alternativa, com o [Homebrew](https://brew.sh/), rode este comando:

{{< install-command kind="homebrew-cli" >}}

No Windows, ou sem um script, [use um arquivo compactado](/download/#install-from-an-archive).

Verifique a instalação:

```sh
leapmux --version
```

Depois, inicie o LeapMux e responda às duas perguntas dele:

```sh
leapmux up
```

A página [Início rápido](/docs/getting-started/quick-start/#install-and-open-leapmux) explica as perguntas e o primeiro acesso pelo navegador. Para um servidor usado por várias pessoas, continue em [Escolher um tipo de instalação](/docs/getting-started/choose-a-setup/#a-team).

## Atualizar {#update}

O LeapMux não se atualiza sozinho. Uma atualização encerra os agentes que estão trabalhando naquele momento. Seus workspaces e suas conversas normalmente são mantidos.

{{< callout type="warning" >}}
O LeapMux é um software em pré-lançamento, e uma nova versão pode não conseguir ler o banco de dados da versão antiga. Se você precisa das suas conversas, encerre o LeapMux ou rode `leapmux down` e copie a pasta `~/.local/share/leapmux/solo` antes da atualização. No Windows, a pasta é `%LOCALAPPDATA%\leapmux\data\solo`.
{{< /callout >}}

- **LeapMux Desktop:** Encerre o aplicativo, baixe o instalador mais recente e instale-o sobre a versão antiga. Com o Homebrew, rode `brew upgrade`.
- **O comando `leapmux`:** Rode novamente o script de instalação ou rode `brew upgrade`. Depois, reinicie o LeapMux, porque a versão antiga ainda está em execução:

  ```sh
  leapmux down
  leapmux up
  ```

Para um servidor, leia primeiro [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/). Essa página explica o backup, a ordem das máquinas e como voltar à versão antiga.

Um pacote do Homebrew pertence a um único canal de versões. Um pacote com o sufixo `@prerelease` recebe apenas pré-lançamentos. Para mudar para o canal estável, desinstale esse pacote antes de instalar o outro.

## Remover {#remove}

1. Remova o que o LeapMux armazenou fora das próprias pastas:
   - **Developer Tools:** Em **Preferences → Developer Tools**, desative **Terminal** e **Coding agents**.
   - **Start at login:** No LeapMux Desktop, abra **Preferences → Desktop** e desative **Start at login**. Se você usa a mesma conta em outros computadores, escolha antes **Override on This Device** ao lado da configuração. Assim, os outros computadores a mantêm.
   - **Senhas e frases secretas de SSH salvas:** No repositório de senhas do seu sistema operacional, como as Chaves do macOS (Keychain), exclua as entradas de `LeapMux SSH Credentials`.
2. Se você usa o `leapmux up`, pare o LeapMux e remova o serviço em segundo plano dele:

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. Encerre o LeapMux Desktop e remova o programa:
   - **macOS:** Mova **LeapMux Desktop** para o Lixo (Trash). Se você ativou o Computer Use, cada Worker mantém uma cópia do **LeapMux Computer Use** no diretório de dados dele. Para remover apenas essa cópia, exclua `LeapMux Computer Use.app` desse diretório. No modo Solo, o diretório padrão do Worker é `~/.local/share/leapmux/solo/worker`. Para revogar o acesso, desative [as duas permissões](/docs/getting-started/operating-system-permissions/#computer-use) nos Ajustes do Sistema (System Settings).
   - **Windows:** Desinstale **LeapMux Desktop** nas configurações do Windows.
   - **Debian e Ubuntu:** Rode `sudo apt remove leapmux-desktop`.
   - **`.AppImage`:** Exclua o arquivo.
   - **Script de instalação:** Em `~/.local/bin`, exclua `leapmux` e `lmx`. No macOS, remova também `LeapMux Service.app`. No Linux, exclua também `leapmux-computer-use`.
   - **Homebrew:** Rode `brew uninstall` com o nome do pacote. No Mac, a remoção de um dos pacotes mantém o outro e os dados compartilhados entre eles.
4. Para excluir também seus workspaces, conversas e logs, exclua as pastas de dados. Não é possível desfazer esta etapa.
   - **macOS e Linux:** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux` e `~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux` e `%LOCALAPPDATA%\leapmux`

   Para excluir apenas os logs do LeapMux Desktop, exclua a pasta `desktop/logs` em `~/.local/state/leapmux`, ou em `%LOCALAPPDATA%\leapmux\state` no Windows.
5. A janela do LeapMux Desktop guarda uma cópia das mensagens e do código que você visualizou. Exclua também estas pastas:
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop` e `~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

Se você usou o LeapMux em um navegador web, limpe, nesse navegador, os dados do site referentes ao endereço do LeapMux.

As worktrees que o LeapMux criou são worktrees normais do Git. Elas permanecem no seu disco até que você as exclua.

## Outras formas de instalar {#other-ways-to-install}

- **Contêiner:** A página [Rodar em um contêiner](/docs/self-hosting/containers/) mostra as imagens para um servidor. Uma imagem não contém nenhum agente de programação, portanto você precisa adicionar um.
- **Compilação a partir do código-fonte:** O arquivo [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) lista as ferramentas e os comandos de compilação.

## Se algo der errado {#if-something-goes-wrong}

- **A tela inicial não permite continuar, ou o aplicativo não abre:** Consulte [Resolver problemas do LeapMux Desktop](/docs/troubleshooting/desktop-app/).
- **Seu terminal não encontra o `leapmux`:** Abra uma nova janela de terminal. Se o problema continuar, adicione ao seu `PATH` a pasta que o script de instalação exibiu.
- **O `leapmux up` não inicia:** Consulte [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/).
