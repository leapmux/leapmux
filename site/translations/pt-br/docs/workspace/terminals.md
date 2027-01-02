---
title: "Terminais"
description: "Abra um shell em uma aba, mostre o terminal Quake sobre as suas abas com uma tecla, reinicie um shell encerrado e escolha os shells que o LeapMux oferece."
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

Uma aba de terminal roda um shell na mesma máquina que os seus agentes. Esta página mostra como abrir uma aba de terminal, como mostrar um shell sobre as suas abas com uma única tecla e o que acontece quando um shell termina.

O shell lê seus arquivos de perfil, portanto tem o prompt, os aliases e o `PATH` que você conhece. Programas que usam a tela inteira também funcionam, como `vim`, `htop` e `tmux`.

## Abrir um terminal {#open-a-terminal}

1. Clique em **New Terminal** na [barra de abas](/docs/workspace/open-a-tab/) ou pressione `⌘T` / `Ctrl+T`. O launcher é aberto.
2. Verifique a pasta e mude-a, se necessário. O launcher começa com [a pasta da aba atual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).
3. Digite um primeiro comando ou deixe a caixa em branco.
4. Pressione `Enter` ou clique em **Open Terminal** ou **Run in Terminal**.

O terminal é aberto no lugar do launcher. Se você digitou um comando, o shell roda esse comando depois de ler seus arquivos de perfil. O shell permanece aberto quando o comando termina.

{{< screenshot src="new-terminal-dialog" alt="Launcher de um terminal com botões para o Worker, o shell, a pasta, Scratch, o modo do Git e Options, o comando git status -sb, a caixa de seleção Keep Draft e o botão Run in Terminal" caption="Verifique o shell e a pasta acima da caixa do primeiro comando." >}}

Os botões acima da caixa têm estas funções:

| Botão | Função |
| --- | --- |
| Worker | A máquina que roda o shell |
| Shell | Outro shell, como `bash` |
| Pasta | A pasta em que o shell é iniciado |
| **Scratch** | [Uma pasta nova e vazia](/docs/agents/start-an-agent/#work-without-a-project) para o shell |
| Modo do Git | Outro branch ou [uma worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | Um título ou uma aba pai para uma [aba filha](/docs/workspace/open-a-tab/#open-a-child-tab) |

Para escrever um comando de várias linhas, pressione `Shift+Enter`. Para abrir o terminal em segundo plano e manter o formulário aberto para o próximo, selecione **Keep Draft**.

Para abrir um shell sem o formulário, abra o menu da seta na barra de abas e escolha um shell em **Terminals**. O shell também é iniciado na pasta da aba atual.

## Terminal Quake {#quake-terminal}

O terminal Quake é um shell em um painel que desliza sobre as suas abas. Use-o para um comando curto, como `git status`, sem uma nova aba. O nome vem do console do jogo Quake.

1. Selecione uma aba. O shell é iniciado na pasta dessa aba.
2. Pressione ``⌃` `` / ``Ctrl+` ``. Use a tecla abaixo de `Esc` e, em um Mac, a tecla Control, não a tecla Command. O painel é aberto.
3. Para ocultar o painel, pressione as mesmas teclas.

{{< screenshot src="quake-terminal" alt="Painel de terminal transparente que cobre a parte superior de três tiles e mostra a saída de git diff --stat" caption="O terminal Quake cobre uma parte dos seus tiles enquanto você o usa." >}}

Cada pasta tem o próprio terminal Quake. Todas as abas que trabalham em uma mesma pasta mostram o mesmo shell, em todos os seus dispositivos. As teclas mostram ou ocultam o painel somente no dispositivo que você está usando. Os comandos `leapmux terminal quake open`, `close` e `toggle` atuam em todas as janelas abertas do LeapMux que têm uma aba na pasta.

O shell continua em execução enquanto o painel está oculto. Ele termina quando você digita `exit` ou quando você fecha ou arquiva a última aba que usa a pasta. Quando você pressiona as teclas novamente, um novo shell é iniciado.

Você pode definir a posição, o tamanho e a velocidade do painel em **Preferences → Terminal**.

## Copiar, colar e rolar {#copy-paste-and-scroll}

- **Copiar:** Selecione o texto. O LeapMux o copia imediatamente.
- **Colar:** Pressione `⌘V` / `Ctrl+Shift+V`.
- **Rolar:** Use a roda do mouse ou pressione `⌥PageUp` e `⌥PageDown` / `Alt+PageUp` e `Alt+PageDown`. Um terminal mantém as últimas 1.000 linhas.
- **Renomear a aba:** Clique duas vezes no nome dela. Quando um programa define um título de janela, somente a dica de ferramenta da aba o mostra.
- **Fonte e cores:** Defina o tamanho do texto e o plano de fundo em **Preferences → Terminal** e o tema de cores em **Preferences → Appearance**.

Quando você seleciona texto com o mouse, uma pequena barra de ferramentas é aberta ao lado da seleção:

- **Quote** e **Paste into Chat** adicionam o texto ao rascunho da sua mensagem para um agente, como um bloco de código.
- **Comment** cria um [rascunho de comentário](/docs/guides/review-a-change/) sobre o texto. Envie-o junto com os seus outros comentários.
- **Ask in Side Chat…** faz uma pergunta sobre o texto em um [chat paralelo](/docs/agents/side-chats/).

{{< screenshot src="terminal-selection" alt="Aba de terminal com a saída de um teste que falhou. Uma linha está selecionada, e a pequena barra de ferramentas ao lado dela tem cinco botões. O último é Ask in Side Chat." >}}

A barra de ferramentas exige um mouse, porque um terminal não aceita uma seleção feita com o dedo. Alguns programas, como o `vim`, podem capturar as ações do mouse. No Windows e no Linux, mantenha `Shift` pressionado para selecionar texto em um programa desse tipo. No macOS, não é possível selecionar texto enquanto o programa captura as ações do mouse.

{{< screenshot src="terminal-pane" alt="Aba de terminal com a saída colorida de git status e de go test" caption="Uma aba de terminal aparece ao lado do diff de um arquivo." >}}

Um ponto em uma aba de terminal informa que algo aconteceu enquanto você estava em outra aba:

- Um programa emitiu o sinal sonoro do terminal ou enviou uma notificação.
- O shell terminou.
- O shell não foi iniciado.

## Quando o shell termina {#when-the-shell-ends}

Um shell continua em execução quando você fecha o navegador, muda para outro workspace ou perde a conexão. O LeapMux mostra a tela atual quando você volta. Para conhecer os eventos que encerram um shell, como a reinicialização do Worker, consulte [O que para e o que continua em execução](/docs/machines/keep-agents-running/).

Depois que o shell termina, a aba permanece aberta e mostra a última saída com o código de saída. O nome da aba aparece riscado.

- Para iniciar um novo shell na mesma pasta, pressione `Enter`. O LeapMux mantém a saída antiga acima dele e não roda novamente o primeiro comando.
- Para fechar a aba, pressione `Ctrl+D`.

Quando você fecha uma aba de terminal, o LeapMux encerra o shell e todos os programas iniciados por esse shell. O LeapMux [pergunta antes](/docs/workspace/tabs/#close-a-tab) quando um programa ainda está em execução.

## Usar o comando leapmux em um terminal {#use-the-leapmux-command-in-a-terminal}

Com o comando `leapmux`, você controla seus workspaces pelo shell. Todo terminal tem esse comando com um login próprio, exceto na versão `.AppImage` do LeapMux Desktop. Nela, primeiro [instale o comando](/docs/getting-started/installation/#install-the-leapmux-command). Por exemplo, este comando mostra o status da aba:

```sh
leapmux tab get
```

Um terminal Quake pertence a uma pasta, e não a uma aba. Por isso, nesse terminal, um comando como `leapmux tab get` precisa de um destino. Consulte [Comandos dentro de uma aba](/docs/cli/inside-a-tab/).

Para abrir terminais, rodar comandos neles e ler a saída deles a partir de um script, consulte [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/) e [os comandos de terminal](/docs/reference/commands/terminals/).

## Escolher os shells que o LeapMux oferece {#choose-the-shells-that-leapmux-offers}

O [Worker](/docs/machines/workers/), que é o programa que roda seus terminais, procura shells quando é iniciado. Ele oferece primeiro o seu shell padrão e depois cada um destes shells que encontra no próprio `PATH`: `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` e `powershell`.

O shell padrão é o primeiro destes que existir:

1. O valor de `LEAPMUX_DEFAULT_SHELL`
2. O valor de `SHELL`
3. O shell de login da sua conta ou, no Windows, o PowerShell

Para oferecer outra lista, defina `LEAPMUX_SHELLS` no ambiente do Worker. Separe os shells com `:` ou, no Windows, com `;`. Cada um é um nome ou um caminho completo. Por exemplo, com `LEAPMUX_SHELLS=/bin/bash:fish`, o Worker oferece o shell padrão, `/bin/bash` e `fish`.

O Worker lê essas variáveis somente quando é iniciado. Um Worker que roda como serviço não vê as variáveis do seu shell. A página [Rodar como serviço](/docs/self-hosting/services/) mostra como fornecer variáveis a ele.

## Se algo der errado {#if-something-goes-wrong}

### Um shell não aparece na lista {#a-shell-is-missing-from-the-list}

O Worker procura shells somente quando é iniciado e somente no próprio `PATH`. Enquanto ele não for reiniciado, abra um terminal e digite o nome do novo shell. Para que o Worker procure novamente agora, [reinicie-o](/docs/machines/workers/). A reinicialização encerra todos os shells e todos os turnos em andamento nessa máquina, portanto espere até que o trabalho deles esteja concluído.

### A tecla do terminal Quake não faz nada {#the-key-for-the-quake-terminal-does-nothing}

Em um teclado japonês, essa tecla pode mudar o método de entrada. Escolha outra tecla para **Toggle Quake Terminal** em **Preferences → Keyboard Shortcuts**.

### O nome da aba está esmaecido {#the-name-of-the-tab-is-faded}

A máquina está offline, ou o seu dispositivo perdeu a conexão. O shell ainda pode estar em execução. O LeapMux mostra a saída dele novamente quando a conexão volta.

## Páginas relacionadas {#related}

- [Iniciar um agente](/docs/agents/start-an-agent/): como escolher uma pasta e os outros campos do launcher.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/): todas as teclas que funcionam em um terminal.
- [Preferências](/docs/preferences/settings/): fontes, cores e o terminal Quake.
