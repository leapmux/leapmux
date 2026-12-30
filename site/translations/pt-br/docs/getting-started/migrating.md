---
title: "Migrar do tmux ou de outra ferramenta"
description: "Leve agentes, shells e scripts do tmux para o LeapMux em seis etapas, consulte suas tarefas diárias do tmux e traga worktrees do Orca, do Herdr ou do Paseo."
type: docs
weight: 6
source_blob: e90725e157139f08c690d32c8be3e75a77738696
---

Esta página mostra como levar para o LeapMux o trabalho que você faz no `tmux`, uma sessão por vez. Você pode manter o `tmux` aberto durante esse processo. Se você usa o Orca, o Herdr, o cmux, o T3 Code ou o Paseo, vá para [Migrar de outra ferramenta](#move-from-another-tool).

## Antes de começar {#before-you-start}

- Instale e abra o LeapMux. A página [Início rápido](/docs/getting-started/quick-start/) mostra como fazer isso e explica as partes da janela.
- Saiba quais sessões do `tmux` você tem. O comando `tmux ls` as exibe.

Estes são os termos que mudam:

| tmux | LeapMux |
| --- | --- |
| Sessão | Workspace |
| Janela | Aba |
| Painel | Tile, que contém uma ou mais abas |
| Servidor | O aplicativo ou serviço do LeapMux, que mantém seus agentes e shells em execução |

O que mais muda é a forma como você vê um agente. No `tmux`, você vê o terminal do agente. No LeapMux, você vê um chat com o diff de cada edição. O LeapMux oferece esse chat para {{< agent-provider-count >}} [agentes compatíveis](/agents/), e qualquer outro agente roda em uma aba de terminal, como antes.

## Transferir o seu trabalho {#move-your-work}

{{% steps %}}

### Abrir o launcher {#open-the-launcher}

Pressione `⌥⌘N` / `Ctrl+Alt+N` ou clique em **New Workspace** (**+**) ao lado de **Workspaces** na barra lateral esquerda. Com isso, aparece o launcher, que é o formulário que abre uma aba. O LeapMux cria um workspace para a primeira aba que você abrir nele.

### Encerrar o agente no tmux {#end-the-agent-in-tmux}

Deixe o agente terminar o turno e, depois, encerre-o no `tmux`. O agente mantém a conversa no disco. Não rode a mesma conversa em dois programas ao mesmo tempo, porque isso pode danificá-la.

### Continuar a conversa no LeapMux {#continue-the-conversation-in-leapmux}

1. No launcher, mantenha **Agent** selecionado. Abaixo da caixa de mensagem, selecione o agente que você usou no `tmux`.
2. Clique no botão de pasta acima da caixa de mensagem, selecione a pasta em que você rodou o agente e clique em **Use Folder**.
3. Clique em **Options**.
4. Selecione sua conversa em **Resume an existing session**.
5. Digite uma mensagem como `What did we do last?` e clique em **Send**.

O agente responde com base na conversa anterior. O chat pode começar sem as mensagens antigas, mas o agente ainda se lembra delas.

A barra lateral esquerda mostra o novo workspace. Clique duas vezes no título dele e digite o nome da sua sessão do `tmux`.

### Abrir seus shells {#open-your-shells}

Na barra de abas, clique em **New Terminal**, selecione uma pasta e clique em **Open Terminal**. Um shell é aberto em uma nova aba. Inicie nela o seu servidor ou o seu visualizador de logs.

### Organizar os tiles {#arrange-the-tiles}

Clique em **Split Vertically**, na extremidade direita da barra de abas, para ter dois tiles lado a lado, ou em **Split Horizontally**, para ter um acima do outro. O novo tile fica vazio. Clique com o botão direito em uma aba, escolha **Move to Tile** e selecione o tile vazio. Você também pode clicar no tile e abrir uma nova aba nele.

### Fechar a sessão antiga {#close-the-old-session}

Quando tudo estiver em execução no LeapMux, feche a sessão do `tmux`. Este comando encerra todos os programas que ainda estão em execução nela:

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

Um servidor do `tmux` mantém seus programas em execução depois que você se desconecta dele. Para ter o mesmo resultado com o LeapMux, leia [O que para e o que continua em execução](/docs/machines/keep-agents-running/) antes de fechar a janela pela primeira vez.

## Suas tarefas diárias do tmux {#your-daily-tmux-tasks}

`prefix` é a tecla de prefixo do `tmux`, que é `Ctrl+B` por padrão. Cada atalho mostra primeiro o macOS e, depois, o Windows e o Linux. Os comandos rodam em uma aba de terminal do LeapMux, e `leapmux tree` exibe o ID de cada workspace, tile e aba. Um dos comandos é para o seu próprio programa de terminal, fora do LeapMux: `leapmux terminal attach` mostra nele um terminal do LeapMux.

| Tarefa | tmux | Aplicativo do LeapMux | Comando |
| --- | --- | --- | --- |
| Iniciar uma sessão | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| Listar o que está em execução | `tmux ls` | A barra lateral esquerda | `leapmux tree` |
| Sair e deixar tudo em execução | `prefix d` | Feche a janela, depois de ler [o que continua em execução](/docs/machines/keep-agents-running/) | `Ctrl+]` sai de `leapmux terminal attach` |
| Voltar | `tmux attach -t api` | Abra o LeapMux e clique no workspace | `leapmux terminal attach <terminal>` |
| Abrir uma janela com um shell | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| Ir para a próxima janela | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| Dividir lado a lado | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| Dividir um acima do outro | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| Renomear uma janela | `prefix ,` | Clique duas vezes na aba | `leapmux tab rename <tab> <title>` |
| Rolar para cima | `prefix [` | Role a tela ou use `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Fechar um painel | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| Abrir um shell por um momento | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| Encontrar o painel que precisa de você | Uma marca de sinal sonoro (bell) na janela | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

Um navegador web reserva alguns desses atalhos para si, como o de abrir uma nova aba. A página [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/) lista todos eles e mostra como alterar um atalho.

Em uma aba de terminal no Windows e no Linux, `Ctrl+]` vai para a próxima aba e, por isso, não sai de `leapmux terminal attach`. Se você rodar esse comando em uma aba de terminal, adicione `--detach ctrl-b`. Assim, `Ctrl+B` sai dele.

Algumas partes do `tmux` não têm equivalente no LeapMux:

- O LeapMux não tem tecla de prefixo e não lê o `.tmux.conf`.
- Um tile não tem zoom. Pressione `⇧⌘O` / `Ctrl+Shift+O` para mostrar uma aba em uma janela flutuante sobre os tiles.
- Não é possível digitar em vários terminais ao mesmo tempo.

## Substituir seus scripts {#replace-your-scripts}

Um script para o `tmux` digita em um painel, espera algum tempo e lê a tela. Já um comando `leapmux` aguarda automaticamente o resultado. Rode estes exemplos em uma aba de terminal do LeapMux, em que o comando está pronto para uso. A página [Usar a linha de comando](/docs/cli/cli-guide/) explica como obtê-lo em outros terminais. O pacote `.AppImage` para Linux não tem o comando `leapmux`; nesse caso, [instale também o comando](/docs/getting-started/installation/#install-the-leapmux-command).

Este script do `tmux` roda os testes em um painel e sempre espera 60 segundos:

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

No LeapMux, o mesmo trabalho fica assim. O segundo comando retorna quando o terminal mostra `DONE` e falha depois de 10 minutos:

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

Um agente não precisa de terminal. Substitua `<agent>` pelo título ou pelo ID da aba dele. O comando exibe a resposta quando o agente termina:

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## Migrar de outra ferramenta {#move-from-another-tool}

As worktrees do Orca, do Herdr, do cmux, do T3 Code e do Paseo são worktrees comuns do Git. O LeapMux pode abri-las onde elas estão.

{{< callout type="warning" >}}
Não exclua nem arquive a tarefa na ferramenta antiga antes de terminar a migração. Se você fizer isso, o Orca e o Paseo excluem a worktree dela, e o Orca exclui também o branch.
{{< /callout >}}

1. Rode `git worktree list` no seu repositório. O comando exibe a pasta de cada worktree.
2. Encerre o agente na ferramenta antiga.
3. No LeapMux, clique em **New Agent** na barra de abas e selecione a pasta da worktree.
4. Clique em **Options** e procure a conversa em **Resume an existing session**. Ela estará lá se o agente tiver salvado a conversa no local habitual. Caso contrário, inicie uma nova conversa.

Estes pontos variam conforme a ferramenta:

- **Orca:** Um workspace no Orca é uma única worktree. Um workspace no LeapMux pode conter abas de várias worktrees e de vários repositórios. O LeapMux não roda nenhum script de preparação do `orca.yaml`; por isso, peça ao agente que instale as dependências.
- **Herdr:** Um espaço ou um workspace se torna um workspace, e um painel se torna um tile. Um agente se torna um chat. Para manter a interface de terminal dele, inicie-o em uma aba de terminal.
- **cmux:** Primeiro, desative “Clean Up Agent Worktrees” nas configurações do cmux. Essa opção remove as worktrees dos agentes que terminaram e está ativada por padrão. Em scripts, `leapmux agent send --wait` substitui `cmux chat send`.
- **T3 Code:** Uma thread se torna uma aba de agente. O LeapMux não roda nenhum script de preparação do `t3.json`.
- **Paseo:** Uma sessão se torna uma aba de agente. O LeapMux não roda nenhum hook de preparação do `paseo.json` e não copia nenhum arquivo indicado em `.worktreeinclude`.

As páginas da seção [Comparação](/compare/) descrevem cada ferramenta em detalhes e informam quando ela é a melhor escolha.

## Deixar seu agente fazer a migração {#let-your-agent-do-it}

Cole este prompt no agente de programação que você usa agora:

{{< copy-prompt label="Peça ao seu agente de programação que planeje a migração" >}}
Leia https://leapmux.dev/agent-guide.md. Depois, examine meus repositórios Git, as CLIs de agentes de programação que tenho instaladas e meus scripts do tmux ou de worktrees. Recomende um tipo de instalação do LeapMux, me ajude a instalá-lo e me diga como fica cada um dos meus scripts com o comando leapmux. Não altere nada antes de eu concordar.
{{< /copy-prompt >}}

## Próximos passos {#next-steps}

- [Rodar agentes em paralelo](/docs/guides/parallel-agents/): divida uma tarefa entre vários agentes e worktrees.
- [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/): substitua o `ssh` e uma sessão remota do `tmux`.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/): aprenda os primeiros atalhos e altere os demais.
