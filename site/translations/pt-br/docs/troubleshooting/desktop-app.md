---
title: "Resolver problemas do LeapMux Desktop"
description: "Resolva problemas do LeapMux Desktop: Connect desativado, erro na tela inicial, agentes que param quando você fecha a janela ou comando leapmux ausente."
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

Esta página ajuda quando o LeapMux Desktop não inicia, não se conecta ou encerra seus agentes. Faça todas as verificações no computador que apresenta o problema.

A **tela inicial** é a primeira tela do LeapMux Desktop, com os cartões **Solo** e **Distributed**.

## A tela inicial solicita Acesso Total ao Disco (macOS) {#the-start-screen-asks-for-full-disk-access-macos}

A tela inicial mostra o cartão **Full Disk Access required** (Acesso Total ao Disco necessário), e não é possível clicar em **Connect**.

No modo Solo, o LeapMux Desktop roda seus agentes neste Mac e mostra as pastas da sua pasta pessoal. O macOS bloqueia algumas dessas pastas até que você conceda o acesso ao LeapMux Desktop.

1. No cartão, clique em **Open System Settings**. A página Acesso Total ao Disco (Full Disk Access) é aberta.
2. Ative **LeapMux Desktop** na lista.
3. Volte ao LeapMux Desktop. Ele é reiniciado automaticamente em alguns instantes, e **Connect** passa a funcionar.

Você não precisa desse acesso para **Distributed**, porque nesse modo seus agentes rodam em outras máquinas. A exceção é a configuração **Run local Worker on this device**, que também roda agentes neste Mac. Quando o acesso está ausente, **Preferences → Desktop** mostra um aviso com o botão **Open Settings**. Depois de conceder o acesso, encerre o LeapMux Desktop e abra-o novamente.

## A tela inicial informa “the data directory is in use by another instance” {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

O LeapMux já está em execução neste computador, geralmente porque você o iniciou com `leapmux up`. No modo Solo, o LeapMux Desktop usa os mesmos dados que o `leapmux up`, portanto apenas um deles pode estar em execução por vez.

Para ver a instância em execução, digite este comando em um terminal:

```sh
leapmux daemon solo status
```

Em seguida, escolha uma destas opções:

- **Manter a instância em execução.** Selecione **Distributed** na tela inicial, digite `http://127.0.0.1:4327`, clique em **Connect** e faça login. Você também pode abrir esse endereço em um navegador. Você vê os mesmos workspaces.
- **Usar o LeapMux Desktop.** Isso encerra os agentes e os terminais da instância em execução. Rode estes dois comandos e clique novamente em **Connect**:

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  O segundo comando remove o serviço em segundo plano. Se você não rodar esse comando, o serviço inicia novamente quando você faz login no computador ou quando o computador é ligado, e este erro reaparece.

Quando o `leapmux daemon solo status` não mostra nenhuma instância em execução, ou se você nunca instalou o comando `leapmux`, uma parte de uma execução anterior do LeapMux Desktop ainda está ativa. Reinicie o computador.

## A tela inicial informa “cannot reach Hub” {#the-start-screen-says-cannot-reach-hub}

O LeapMux Desktop não encontrou nenhum Hub no endereço que você digitou para **Distributed**.

1. Abra o mesmo endereço em um navegador neste computador.
2. Se o navegador não mostrar nenhuma página do LeapMux, o Hub não está em execução ou a sua rede não consegue acessá-lo. Verifique a sua VPN e fale com a pessoa responsável pelo Hub.
3. Se o navegador mostrar a página, compare os dois endereços. O LeapMux Desktop usa `https://` quando você omite a primeira parte. Para um Hub sem HTTPS, digite o endereço completo, como `http://192.168.1.20:4327`.

## O aplicativo abre no modo errado ou com o Hub errado {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

Ao iniciar, o LeapMux Desktop se conecta de acordo com a sua última escolha. Para escolher novamente, clique no botão **Menu** (☰) e em **Switch Mode…**. Se você vir a página de login de um Hub, clique em **Switch Mode…** no final dela. Em seguida, a tela inicial aparece.

A troca de modo encerra os agentes e os terminais que o LeapMux Desktop roda neste computador. Se algum deles ainda estiver trabalhando, o LeapMux pede uma confirmação antes.

## Meus agentes pararam quando fechei a janela {#my-agents-stopped-when-i-closed-the-window}

Fechar a janela encerra o LeapMux Desktop, e os agentes que rodam nele param também. Para evitar isso:

1. Abra **Preferences → Desktop**.
2. Ative **Menu bar icon** no macOS ou **Tray icon** no Windows e no Linux.

A partir de agora, fechar a janela apenas a oculta. Para vê-la novamente, escolha **Show LeapMux** no menu do ícone.

Suas conversas não foram perdidas. Abra o LeapMux Desktop e selecione a aba do agente. O LeapMux não repete um turno que foi interrompido. Se você vir **Resume** acima do composer, que é a caixa de mensagem do chat, clique nesse botão. Em seguida, envie uma mensagem como “Continue de onde você parou”. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) lista todos os outros casos, como a suspensão e o logout.

## O ícone da bandeja não aparece no Linux {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** mostra “LeapMux could not create a tray icon on this desktop” (o LeapMux não conseguiu criar um ícone da bandeja nesta área de trabalho) abaixo de **Tray icon**. O seu sistema não tem uma biblioteca para esse tipo de ícone.

1. Instale a biblioteca. No Debian e no Ubuntu, rode `sudo apt install libayatana-appindicator3-1`.
2. Em **Preferences → Desktop**, desative **Tray icon** e ative-o novamente.

Enquanto o ícone não aparece, fechar a janela encerra o LeapMux Desktop.

## O launcher mostra “No agents available” {#the-launcher-shows-no-agents-available}

O launcher é o formulário que abre uma aba. O LeapMux Desktop não instala agentes. Ele encontra os agentes que funcionam no seu próprio shell neste computador. No Windows, esse shell é o PowerShell; por isso, o LeapMux não encontra um agente que você instalou apenas no WSL.

Abra uma aba de terminal no LeapMux e inicie o seu agente nela, por exemplo, com `claude`. Se isso funcionar, clique em **Refresh Agents and Models** no menu do agente, no launcher. Se o shell não encontrar o comando, consulte [Resolver problemas de agentes e terminais](/docs/troubleshooting/agents-and-terminals/).

## Um terminal informa que o `leapmux` não foi encontrado {#a-terminal-says-that-leapmux-is-not-found}

Esta seção trata do seu próprio terminal, fora do LeapMux. O que fazer depende de como você instalou o LeapMux Desktop:

- **macOS:** Abra **Preferences → Developer Tools**. Na linha deste computador, ative a opção na coluna **Terminal**. Em seguida, abra uma nova janela de terminal.
- **Windows e o pacote `.deb` no Linux:** O instalador adiciona o comando. Abra uma nova janela de terminal.
- **O arquivo `.AppImage` no Linux:** Ele não contém o comando, portanto uma aba de terminal no LeapMux também não o tem. [Instale também o comando `leapmux`](/docs/getting-started/installation/#install-the-leapmux-command).

## O LeapMux Desktop não abre {#leapmux-desktop-does-not-open}

Inicie o aplicativo em um terminal. No macOS e no Linux, ele mostra os erros nesse terminal.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

No caso do arquivo `.AppImage`, rode o próprio arquivo. Se ele informar que não encontra o `fusermount`, adicione a opção `--appimage-extract-and-run`.

Se a saída contiver ``version `GLIBC_2.39' not found``, o seu sistema é antigo demais para o LeapMux Desktop. A página [Instalar o LeapMux](/docs/getting-started/installation/#install-leapmux-desktop) mostra quais sistemas são compatíveis e o que usar em um sistema mais antigo.
{{< /tab >}}
{{< tab name="Windows" >}}
No Windows, o aplicativo não mostra nada em um terminal. Leia o [arquivo de log](#where-the-log-of-leapmux-desktop-is) dele. Em seguida, rode o [instalador](/download/#windows) novamente. O aplicativo precisa do Microsoft Edge WebView2, e o instalador o adiciona quando ele está ausente.
{{< /tab >}}
{{< /tabs >}}

Adicione a saída e o [arquivo de log](#where-the-log-of-leapmux-desktop-is) ao seu [relato](/docs/troubleshooting/#report-a-problem).

## Onde fica o log do LeapMux Desktop {#where-the-log-of-leapmux-desktop-is}

O LeapMux Desktop grava um arquivo de log a cada inicialização. No modo Solo, o arquivo também contém as mensagens do Hub e do Worker que rodam dentro do aplicativo.

Para abrir a pasta, clique no botão **Menu** (☰), escolha **About LeapMux Desktop…** e clique em **Open Log Folder**. A caixa de diálogo também mostra o caminho do arquivo atual. A tela inicial mostra o mesmo caminho e o mesmo botão abaixo de um erro.

Quando o aplicativo não abrir, abra a pasta manualmente:

| Sistema | Pasta |
| --- | --- |
| macOS e Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

Quando você ordena os arquivos por nome, o mais recente é o último. O LeapMux Desktop mantém os arquivos da inicialização atual e das dez inicializações anteriores. Para cada inicialização, ele mantém cerca de 12 MiB, em arquivos que terminam com `.log`, `.log.1` e `.log.2`. O arquivo `.log` é o mais recente dos três.

O LeapMux não grava nesse arquivo nenhuma senha, nenhum token e nenhum texto dos seus chats. O arquivo contém, no entanto, os nomes de pastas e branches e os endereços do seu Hub e dos seus túneis. Ele também contém mensagens de erro de agentes e do Git, e o LeapMux não consegue verificar o que outro programa grava. Leia o arquivo antes de enviá-lo a alguém.

### Mensagens da janela {#messages-of-the-window}

O arquivo de log não contém as mensagens da própria janela, como um erro ao renderizar um chat. O Web Inspector mostra essas mensagens, e somente enquanto o aplicativo está em execução.

1. Clique no botão **Menu** (☰) e escolha **Open Web Inspector**. Você também pode pressionar `⌥⌘I` / `Ctrl+Alt+I`.
2. Selecione a aba **Console** do inspetor.
3. Para ver mais detalhes, ative **Debug logging** em **Preferences → Advanced**.
4. Repita as etapas que causam o problema e copie as mensagens.

Se você roda o LeapMux com `leapmux up`, o comando `leapmux daemon solo logs` mostra o log.
