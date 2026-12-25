---
title: "Workspaces"
description: "Crie um workspace, encontre uma aba na barra lateral, fixe workspaces e pastas, arquive ou exclua trabalhos antigos e use um workspace em vários dispositivos."
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

Um **workspace** reúne as abas de um mesmo trabalho, como uma nova funcionalidade ou uma correção de bug. As abas dele podem usar qualquer pasta em qualquer uma das suas máquinas. Esta página mostra como criar um workspace, como encontrar uma aba nele e como guardar trabalhos antigos.

Você vê um workspace por vez. Os agentes e os terminais dos seus outros workspaces continuam em execução. Um workspace pertence à sua conta, e não é possível compartilhá-lo com outra pessoa. Somente os seus dispositivos e os seus Workers têm a chave do título dele. A página [Modelo de confiança](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) explica o que isso protege.

## Criar um workspace {#create-a-workspace}

Um workspace começa com a primeira aba. O LeapMux cria o workspace quando essa aba é aberta.

1. Clique em **New Workspace** (**+**) ao lado de **In Progress** na barra lateral esquerda ou pressione `⌥⌘N` / `Ctrl+Alt+N`. O launcher, que é o formulário que abre uma aba, aparece com o título **Start Working**.
2. Escolha a máquina e a pasta e [abra a primeira aba](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Launcher com o título Start Working, os botões para a máquina, a pasta e Scratch, uma mensagem para o agente e uma observação de que a primeira aba é aberta em um novo workspace" caption="A primeira aba é aberta em um novo workspace." >}}

O novo workspace é aberto, e a barra lateral mostra o título dele. O LeapMux usa como título o primeiro destes itens que existir:

1. O início da sua mensagem para o agente.
2. O primeiro comando de um terminal.
3. O branch de uma nova worktree.
4. O nome da pasta.

Para mudar o título, clique duas vezes nele. Se você for para outro workspace antes de abrir a aba, o LeapMux não cria nenhum workspace. Ele mantém o texto que você digitou no launcher.

O menu **`⋯`** ao lado de **Workspaces** oferece outras formas de começar:

- **Em um repositório:** Escolha um repositório em **New Workspace In**. O launcher já começa nessa pasta, com o último [modo do Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que você usou nela. O menu lista até oito repositórios usados pelas suas abas abertas.
- **Sem um projeto:** Escolha **New Scratch Agent** ou **New Scratch Terminal**. Nesse caso, o launcher usa uma [pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project). O botão com a caixa ao lado de **In Progress** faz o mesmo que **New Scratch Agent**. Em uma barra lateral larga, como no celular, esse botão mostra **+ Scratch**.

{{< screenshot src="workspace-section-menu" alt="Menu da seção Workspaces com New Workspace, New Scratch Agent, New Scratch Terminal, quatro repositórios em New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All e Locate Active Tab" caption="Este é o menu ao lado de Workspaces." >}}

## Navegar na barra lateral {#find-your-way-in-the-sidebar}

A barra lateral mostra os seus workspaces fixados em **Pinned** e os outros em **In Progress**. Abaixo de cada workspace, ela agrupa as abas por local:

- Um **checkout** é uma cópia de trabalho de um repositório. A linha dele mostra o repositório e o branch, como `payments-api · main`.
- Uma **pasta** sem Git mostra o próprio caminho.
- Uma **pasta Scratch** mostra `Scratch` e o nome da máquina dela.
- **Viewers** contém as abas que não pertencem a nenhuma pasta, como uma imagem.

Muitos workspaces têm um único local. Nesse caso, a linha do workspace também mostra o local, como `Fix the login · fix-login`, e as abas vêm logo abaixo dela. Quando o local tem o mesmo texto que o título, a linha o mostra uma única vez.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral esquerda com três workspaces, um deles aberto com três checkouts e as abas deles, a seção Archived, dois Workers e a seção Usage" caption="Cada workspace lista as abas abaixo do repositório e do branch que elas usam." >}}

Uma marca de seleção indica a aba que você está vendo. O número no fim da linha de um workspace indica quantas abas abertas ele tem.

| Para | Faça isto |
| --- | --- |
| Ir para um workspace | Clique no título dele |
| Ir para uma aba em qualquer workspace | Clique na aba |
| Encontrar um workspace ou uma aba pelo nome | Abra a [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) com `⇧⌘P` / `Ctrl+Shift+P` |
| Mostrar a aba atual na barra lateral | Clique na mira ao lado de **Workspaces** |
| Mostrar outra aba da barra de abas na barra lateral | Clique com o botão direito na aba e escolha **Locate in Sidebar** |
| Renomear um workspace | Clique duas vezes no título dele |
| Manter um workspace no topo | Escolha **Pin Workspace** no menu dele |
| Abrir o menu de uma linha | Clique em **`⋯`** ou clique com o botão direito na linha |
| Ocultar os workspaces de que você não precisa agora | Escolha **Filter Workspaces** no menu de **Workspaces** e digite uma parte do título |
| Mudar a ordem | Escolha **Sort By** no menu de **Workspaces** |

A lista abaixo do título **Workspaces** reúne, de todos os workspaces, as [abas que precisam de você](/docs/workspace/attention/).

Para colocar os workspaces na ordem que você quiser, mantenha **Sort By → Manual** e arraste uma linha. Não é possível arrastar uma linha para outra posição enquanto um filtro ou outra ordenação está ativa. Um workspace fixado permanece acima dos outros.

## Fixar um repositório ou uma pasta {#pin-a-repository-or-a-folder}

A barra lateral mostra um checkout somente enquanto uma aba o usa. Fixe o checkout para manter a linha dele depois de fechar a última aba.

1. Abra o menu **`⋯`** do checkout ou da pasta na barra lateral.
2. Escolha **Pin Checkout** ou **Pin Folder**. A linha mostra um alfinete.

{{< screenshot src="checkout-pins" alt="Menu da barra lateral de um checkout fixado com New Tab Here, Inspect Changes, Unpin e os comandos de branch e de worktree" caption="Este é o menu de um checkout fixado." >}}

O menu de um checkout fixado tem estes comandos:

- **New Tab Here** abre o launcher para esse local. Todas as linhas têm esse comando.
- **Inspect Changes** mostra os arquivos alterados do checkout na seção **Files**. Você não precisa de uma aba aberta para isso.
- **Unpin** desafixa o checkout. O comando não altera nenhum arquivo nem fecha nenhuma aba.

Um checkout fixado permanece fixado quando você troca o branch dele. Fixar uma pasta não dá aos seus agentes acesso a ela.

## Mover um checkout para um workspace próprio {#move-a-checkout-to-its-own-workspace}

Dê a um checkout um workspace próprio quando um mesmo workspace reúne dois trabalhos diferentes. Abra o menu **`⋯`** do checkout na barra lateral e escolha uma destas opções:

- **Move Checkout to New Workspace** move todas as abas do checkout para um novo workspace e abre esse workspace. O título é o nome do branch, ou o nome da pasta do repositório quando o checkout está no branch padrão ou não está em nenhum branch.
- **Archive Checkout Tabs…** também move as abas e, em seguida, arquiva o novo workspace. Os agentes e os terminais dessas abas são encerrados.

O menu tem esses comandos somente quando o workspace também tem abas em outro local. Se o LeapMux não conseguir mover uma aba, uma mensagem informa quantas abas não foram movidas. Nesse caso, o novo workspace é aberto, e o LeapMux não o arquiva.

Na linha de comando, `leapmux workspace move-checkout <workspace> <path>` move as abas de um checkout. Para arquivar o novo workspace, acrescente `--archive`.

## Arquivar ou excluir um workspace {#archive-or-delete-a-workspace}

Arquive um workspace quando quiser manter os históricos das conversas dele. Exclua-o quando não precisar deles.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes e terminais em execução | São encerrados | São encerrados |
| Abas, históricos das conversas e layout | São mantidos, somente leitura | São perdidos |
| Arquivos, branches e worktrees | Permanecem no disco | Permanecem no disco, exceto uma pasta Scratch que você opte por excluir |
| Como reverter | **Unarchive** | Não é possível |

{{< callout type="warning" >}}
Não é possível desfazer a exclusão de um workspace.
{{< /callout >}}

1. Abra o menu **`⋯`** do workspace.
2. Escolha **Archive** ou **Delete**.
3. Confirme na caixa de diálogo.

Quando você exclui um workspace que usa uma [pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project), a caixa de diálogo tem uma caixa de seleção para excluir também a pasta. Essa opção exclui todos os arquivos da pasta, e não é possível desfazer a exclusão. A caixa de seleção não aparece enquanto a máquina está offline.

Você também pode arrastar o workspace para a seção **Archived**. Isso abre a mesma caixa de diálogo.

Se uma máquina estiver offline nesse momento, os agentes e os terminais dela são encerrados quando ela se conecta novamente.

Um workspace arquivado é movido para a seção **Archived**. Você pode ler os históricos das conversas dele, mas não pode enviar uma mensagem, abrir uma aba nem mudar de branch.

Para continuar o trabalho, escolha **Unarchive** no menu do workspace. O LeapMux inicia os agentes dele novamente e retoma as filas deles. O turno que o arquivamento interrompeu não continua, portanto peça ao agente que prossiga. Para iniciar um novo shell em um terminal, pressione `Enter` nele.

O menu **`⋯`** ao lado de **Archived** tem mais dois comandos. **Unarchive All** desarquiva todos os workspaces arquivados. **Empty Archive…** exclui todos os workspaces arquivados.

Um workspace excluído deixa as worktrees dele no disco. Para removê-las, consulte [Limpar worktrees antigas](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). Para conhecer os outros eventos que encerram um agente, consulte [O que para e o que continua em execução](/docs/machines/keep-agents-running/).

## Usar um workspace em vários dispositivos {#use-a-workspace-on-several-devices}

Você vê os mesmos workspaces em todos os navegadores e em todas as instalações do LeapMux Desktop que fazem login no mesmo Hub com a sua conta. Uma alteração em um dispositivo aparece imediatamente nos outros. Se dois dispositivos alterarem a mesma coisa no mesmo momento, a alteração mais recente prevalece.

| Igual em todos os dispositivos | Separado em cada dispositivo |
| --- | --- |
| Os workspaces, os títulos, a ordem e os itens fixados deles | O workspace, o tile e a aba que você está vendo |
| As abas e os títulos delas | O texto que você digitou, mas não enviou |
| Os tiles, os tamanhos deles e as janelas flutuantes | [Rascunhos](/docs/workspace/open-a-tab/#drafts) e a lista de abas fechadas |
| Os agentes, os terminais e a saída deles | A ordenação, os filtros e os grupos recolhidos da barra lateral |

Para abrir os workspaces do seu computador no celular ou em outro computador, consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).

Somente a última janela que você usou [reproduz o som de fim de turno](/docs/workspace/attention/#hear-when-a-turn-ends).

## Se algo der errado {#if-something-goes-wrong}

### O LeapMux não confirmou o novo workspace {#leapmux-did-not-confirm-the-new-workspace}

A conexão com o Hub pode falhar enquanto o LeapMux cria um workspace. Nesse caso, o launcher mostra o erro e mantém o seu texto. Abra a aba novamente. Se o workspace já existir, o LeapMux o usa, portanto você não fica com um segundo workspace.

Se o workspace for aberto sem um layout, clique em **Retry Load**.

### Uma linha mostra “Locked workspace” {#a-row-shows-locked-workspace}

Este dispositivo não tem a chave que abre o título. Você ainda pode abrir o workspace e usar as abas dele. A seção [Um dispositivo não consegue ler os títulos](/docs/preferences/account/#a-device-cannot-read-the-titles) mostra como obter a chave.

### Um local fixado mostra um aviso {#a-pinned-location-shows-a-warning}

Passe o ponteiro sobre a linha para ver o caminho salvo e o motivo. Depois, use o menu da linha.

| Rótulo | Significado | O que fazer |
| --- | --- | --- |
| **Missing** | A pasta não está no caminho salvo. | Coloque a pasta de volta e escolha **Retry**. |
| **Inaccessible** | O LeapMux não consegue ler a pasta. | Corrija as permissões e escolha **Retry**. |
| **Replaced** | O caminho contém outra pasta ou outro repositório. | Abra uma aba nele, fixe a nova linha e desafixe a linha antiga. |

Você pode desafixar uma linha mesmo enquanto a máquina dela está offline. Se um workspace mostrar o botão **Retry Pin Change**, o Hub não confirmou a sua última ação de fixar ou desafixar. Clique no botão para enviá-la novamente.

### Um segundo dispositivo não mostra uma alteração {#a-second-device-does-not-show-a-change}

1. Verifique se os dois dispositivos usam o mesmo Hub e a mesma conta.
2. Verifique se os dois dispositivos mostram o mesmo workspace.
3. Recarregue a página ou reinicie o LeapMux Desktop no dispositivo que mostra o estado antigo.

## Páginas relacionadas {#related}

- [Abas](/docs/workspace/tabs/): feche, reabra e mova as abas de um workspace.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): dê a cada agente uma cópia própria do repositório.
- [Comandos de workspaces e abas](/docs/reference/commands/workspaces-and-tabs/): crie, arquive e exporte workspaces a partir de um script.
