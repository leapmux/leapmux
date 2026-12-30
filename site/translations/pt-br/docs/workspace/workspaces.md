---
title: "Workspaces"
description: "Crie um workspace, encontre uma aba na barra lateral, agrupe os workspaces por repositório, fixe pastas e use um workspace em vários dispositivos."
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

Um **workspace** reúne as abas de um mesmo trabalho, como uma nova funcionalidade ou uma correção de bug. As abas dele podem usar qualquer pasta em qualquer uma das suas máquinas. Esta página mostra como criar um workspace, como encontrar uma aba nele e como manter a barra lateral em ordem.

Você vê um workspace por vez. Os agentes e os terminais dos seus outros workspaces continuam em execução. Um workspace pertence à sua conta, e não é possível compartilhá-lo com outra pessoa. [As suas máquinas guardam o título dele](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), e o Hub não consegue lê-lo.

## Criar um workspace {#create-a-workspace}

Um workspace começa com a primeira aba. O LeapMux cria o workspace quando essa aba é aberta.

1. Clique em **New Workspace** (**+**) ao lado de **Workspaces** na barra lateral esquerda ou pressione `⌥⌘N` / `Ctrl+Alt+N`. O launcher abre com uma saudação acima do formulário. O LeapMux escolhe uma saudação aleatória para cada novo rascunho.
2. Escolha a máquina e a pasta e [abra a primeira aba](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Launcher com os botões para a máquina, a pasta e Scratch, uma mensagem para o agente e uma observação de que a primeira aba é aberta em um novo workspace" caption="A primeira aba é aberta em um novo workspace." >}}

O novo workspace é aberto, e a barra lateral mostra o título dele. O LeapMux usa como título o primeiro destes itens que existir:

1. O início da sua mensagem para o agente.
2. O primeiro comando de um terminal.
3. O branch de uma nova worktree.
4. O nome da pasta.

Para mudar o título, clique duas vezes nele. Uma das suas máquinas precisa estar online para isso. Se você for para outro workspace antes de abrir a aba, o LeapMux não cria nenhum workspace. Ele mantém o texto que você digitou no launcher.

O menu **`⋯`** ao lado de **Workspaces** oferece outras formas de começar:

- **Em um repositório:** Escolha um repositório em **New Workspace In**. O launcher já começa nessa pasta, com o último [modo do Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que você usou nela. O menu lista até oito repositórios usados pelas suas abas abertas.
- **Sem um projeto:** Escolha **New Scratch Agent** ou **New Scratch Terminal**. Nesse caso, o launcher usa uma [pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project). O botão com o ícone de caixa ao lado de **Workspaces** faz o mesmo que **New Scratch Agent**. Quando a barra lateral é larga, esse botão mostra **Scratch**.
- **Em um horário programado ou por uma verificação:** Escolha **New Automation…** para criar uma [automação](/docs/automations/) com workspace próprio.

{{< screenshot src="workspace-section-menu" alt="Menu da seção Workspaces com New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, repositórios em New Workspace In, Filter Workspaces, Compact Indentation, opções de ordenação para workspaces, checkouts e pastas, e abas, Collapse All, Expand All, Locate Active Tab e Memory…" caption="Este é o menu ao lado de Workspaces." >}}

## Navegar na barra lateral {#find-your-way-in-the-sidebar}

A barra lateral mostra primeiro os workspaces fixados, em **Pinned**. Uma linha separa esse grupo dos demais workspaces. Abaixo de cada workspace, a barra lateral agrupa as abas por local:

- Um **checkout** é uma cópia de trabalho de um repositório. A linha dele mostra o repositório e o branch, como `payments-api · main`.
- Uma **pasta** sem Git mostra o próprio caminho.
- Uma **pasta Scratch** mostra `Scratch` e o nome da máquina dela.
- **Viewers** contém as abas que não pertencem a nenhuma pasta, como uma imagem.

Muitos workspaces têm um único local. Nesse caso, a linha do workspace também mostra o local, como `Fix the login · fix-login`, e as abas vêm logo abaixo dela. Quando o local tem o mesmo texto que o título, a linha o mostra uma única vez.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral esquerda com três workspaces, um deles aberto com três checkouts e as abas deles, a seção Archived, dois Workers e a seção Usage" caption="Cada workspace lista as abas abaixo do repositório e do branch que elas usam." >}}

Uma marca de seleção indica a aba que você está vendo. O selo à direita de cada workspace indica quantas abas estão abertas nele. **No tabs** significa que ainda há um checkout fixado ou uma pasta fixada no workspace. **Empty** significa que não há abas abertas nem itens fixados.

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
| Ocultar os workspaces de que você não precisa agora | Escolha **Filter Workspaces** no menu de **Workspaces** e digite uma parte do título (ou do nome do repositório quando **Group by Repository** está ativado) |
| Mudar a ordem | Abra o menu ao lado de **Workspaces** e escolha um nível em **Sort By** |
| Dar mais espaço aos títulos | Escolha **Compact Indentation** no menu de **Workspaces**. Isso também muda a seção **Files**. |
| Tirar da lista um workspace concluído | [Arquive-o ou exclua-o](/docs/workspace/archive-and-delete/) |

A lista abaixo do título **Workspaces** reúne, de todos os workspaces, as [abas que precisam de você](/docs/workspace/attention/).

### Organizar as linhas {#arrange-the-rows}

Abra o menu **`⋯`** ao lado de **Workspaces** ou de **Archived**. Em **Sort By**, escolha um nível. Cada nível começa em **Manual**.

| Nível | O que você pode organizar | Outras opções |
| --- | --- | --- |
| **Workspaces** | Workspaces na mesma seção e no mesmo grupo, com os workspaces fixados primeiro | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | Locais no mesmo workspace, inclusive locais fixados vazios | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | Abas no mesmo local ou abaixo da mesma aba pai, com as abas fixadas primeiro | **Title**, **Type**, **Created** |

Por exemplo, escolha **Title** para **Tabs** e deixe **Checkouts and Folders** em **Manual**. Arraste uma pasta para acima de um checkout. As abas da pasta se movem com ela e permanecem em ordem alfabética. Elas mantêm os próprios tiles e pastas.

Em uma tela sensível ao toque, arraste pela alça à direita de uma linha. Deslize sobre o rótulo para rolar. Com o teclado, coloque o foco em uma linha e pressione `⌥↑` ou `⌥↓` / `Alt+↑` ou `Alt+↓`. Para mover um workspace, limpe o filtro primeiro. Um filtro não impede que você [organize as abas](/docs/workspace/tabs/#move-a-tab) em um workspace visível.

Enquanto você não organizar os locais, o LeapMux lista os checkouts antes das pastas. Depois que você os organiza, um novo local vai para o final. Trocar de branch mantém o checkout no mesmo lugar. Um local não fixado desaparece quando a última aba de nível superior dele deixa esse local.

Em um workspace arquivado aberto, você pode mudar a ordem dos locais e das abas. Você não pode alterar a aba pai, a fixação, o tile nem o workspace de uma aba. Organizar as linhas mantém os agentes, os terminais e as automações parados.

## Agrupar os workspaces por repositório {#group-the-workspaces-by-repository}

Para ver juntos os workspaces de cada repositório, abra o menu **`⋯`** ao lado de **Workspaces** e, em **Sort By**, escolha **Workspaces → Group by Repository**.

{{< screenshot src="workspaces-by-repository" alt="Barra lateral com um grupo para cada repositório e, abaixo deles, os grupos Several repositories e No repository" caption="Cada workspace aparece no grupo do repositório dele." >}}

O grupo de um workspace depende das pastas das abas e das [pastas fixadas](#pin-a-repository-or-a-folder) dele; por isso, não é possível arrastá-lo para outro grupo. Depois dos repositórios, aparecem mais três grupos:

- **Several repositories** (vários repositórios) contém os workspaces com abas ou pastas fixadas em mais de um repositório.
- **No repository** (nenhum repositório) contém os workspaces cujas pastas não estão no Git.
- **Repository not known** (repositório desconhecido) aparece somente enquanto uma máquina está offline, e somente quando este navegador nunca viu as pastas dela.

Para recolher um grupo, clique no cabeçalho dele. Os workspaces fixados permanecem em **Pinned**, e os workspaces arquivados não são agrupados. `leapmux workspace list --by-repository` exibe os mesmos grupos.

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

## Usar um workspace em vários dispositivos {#use-a-workspace-on-several-devices}

Você vê os mesmos workspaces em todos os navegadores e em todas as instalações do LeapMux Desktop que fazem login no mesmo Hub com a sua conta. O Hub compartilha a ordem manual. Em cada dispositivo, **Workspaces** e **Archived** compartilham as três opções de ordenação desse dispositivo. Escolha **Manual** novamente para ver as alterações que outro dispositivo fez na ordem.

| Igual em todos os dispositivos | Separado em cada dispositivo |
| --- | --- |
| Os workspaces, os títulos e os itens fixados deles | O workspace, o tile e a aba que você está vendo |
| As abas, os títulos delas e a ordem manual nos três níveis | O texto que você digitou, mas não enviou |
| Os tiles, os tamanhos deles e as janelas flutuantes | [Rascunhos](/docs/workspace/open-a-tab/#drafts) |
| Os agentes, os terminais e a saída deles | As três opções de ordenação, os filtros e os grupos da barra lateral |
| A [memória compartilhada](/docs/workspace/shared-memory/) | A lista de abas fechadas |

Para abrir os workspaces do seu computador no celular ou em outro computador, consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).

Somente a última janela que você usou [reproduz o som de fim de turno](/docs/workspace/attention/#hear-when-a-turn-ends).

## Se algo der errado {#if-something-goes-wrong}

### O LeapMux não confirmou o novo workspace {#leapmux-did-not-confirm-the-new-workspace}

A conexão com o Hub pode falhar enquanto o LeapMux cria um workspace. Nesse caso, o launcher mostra o erro e mantém o seu texto. Abra a aba novamente. Se o workspace já existir, o LeapMux o usa, portanto você não fica com um segundo workspace.

Se o workspace for aberto sem um layout, clique em **Retry Load**.

### Um workspace não tem título {#a-workspace-has-no-title}

Os títulos ficam nas suas máquinas. Um navegador que já carregou um título continua exibindo esse título offline; caso contrário, quando nenhuma máquina está online, a linha mostra, no lugar do título, quantas abas de cada tipo o workspace tem, como “2 agents, 1 terminal”. Você ainda pode abrir o workspace. Para ver os títulos novamente, inicie uma das suas máquinas.

### Um local fixado mostra um aviso {#a-pinned-location-shows-a-warning}

Passe o ponteiro sobre a linha para ver o caminho salvo e o motivo. Depois, use o menu da linha.

| Rótulo | Significado | O que fazer |
| --- | --- | --- |
| **Missing** | A pasta não está no caminho salvo. | Coloque a pasta de volta e escolha **Retry**. |
| **Inaccessible** | O LeapMux não consegue ler a pasta. | Corrija as permissões e escolha **Retry**. |
| **Replaced** | O caminho contém outra pasta ou outro repositório. | Abra uma aba nele, fixe a nova linha e desafixe a linha antiga. |

Quando o Worker está offline, **Offline** aparece à direita na linha da pasta ou do checkout que você fixou. Você ainda pode desafixar a pasta ou o checkout. Se este dispositivo já identificou o local, você pode mover esse local entre outros locais conhecidos. Um item fixado que mostra apenas **Pinned location** não tem alça de arrastar. Inicie o Worker para identificar o local ou para abrir uma aba nele.

Se um workspace mostrar o botão **Retry Pin Change**, o Hub não confirmou a sua última ação de fixar ou desafixar. Clique no botão para enviá-la novamente.

### Um segundo dispositivo não mostra uma alteração {#a-second-device-does-not-show-a-change}

1. Verifique se os dois dispositivos usam o mesmo Hub e a mesma conta.
2. Verifique se os dois dispositivos mostram o mesmo workspace.
3. Recarregue a página ou reinicie o LeapMux Desktop no dispositivo que mostra o estado antigo.

## Páginas relacionadas {#related}

- [Abas](/docs/workspace/tabs/): feche, reabra e mova abas ou dê a um checkout um workspace próprio.
- [Arquivar ou excluir um workspace](/docs/workspace/archive-and-delete/): guarde trabalhos antigos.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): dê a cada agente uma cópia própria do repositório.
- [Comandos de workspaces e abas](/docs/reference/commands/workspaces-and-tabs/): crie, liste e arquive workspaces a partir de um script.
