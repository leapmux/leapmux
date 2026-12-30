---
title: "Workspaces"
description: "Crie um workspace, encontre a aba que precisa de você, fixe um repositório, arquive ou exclua trabalhos antigos e use um workspace em vários dispositivos."
type: docs
weight: 1
source_blob: 3b83e516b2926382b25b0139a6c37a1337afd93a
---

Um **workspace** reúne as abas de um mesmo trabalho, como uma nova funcionalidade ou uma correção de bug. Esta página mostra como criar um workspace, como encontrar uma aba nele e como guardar trabalhos antigos.

Você vê um workspace por vez. Os agentes e os terminais dos seus outros workspaces continuam em execução. Um workspace pertence à sua conta, e não é possível compartilhá-lo com outra pessoa.

## Criar um workspace {#create-a-workspace}

1. Abra o menu **`⋯`** ao lado de **Workspaces** na barra lateral esquerda.
2. Escolha **New Workspace…** ou pressione `⌥⌘N` / `Ctrl+Alt+N`.
3. Mantenha o título sugerido ou digite o seu. O [Hub](/docs/getting-started/how-it-works/) pode ler o título, portanto não inclua nele um segredo nem um caminho privado.
4. Clique em **Create**.

O novo workspace é aberto e mostra o launcher. Esse é o formulário em que você [abre a primeira aba](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-section-menu" alt="Menu da seção Workspaces com New Workspace, quatro repositórios em New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All e Locate Active Tab" caption="Este é o menu ao lado de Workspaces." >}}

Há duas formas mais rápidas:

- **Pelo launcher:** Quando você não tem nenhum workspace aberto, o LeapMux mostra o launcher sob o título **Start a Workspace**. Abra uma aba nele. O LeapMux cria o workspace e dá a ele um título de três palavras aleatórias.
- **Em um repositório:** Escolha um repositório em **New Workspace In**, no mesmo menu, e clique em **Create**. O launcher já começa nessa pasta, com o último [modo do Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que você usou nela. O menu lista até oito repositórios usados pelas suas abas abertas.

## Navegar na barra lateral {#find-your-way-in-the-sidebar}

Abaixo de cada workspace, a barra lateral agrupa as abas por local:

- Um **checkout** é uma cópia de trabalho de um repositório. A linha dele mostra o repositório e o branch, como `payments-api · main`.
- Uma **pasta** sem Git mostra o próprio caminho.
- **Viewers** contém as abas que não pertencem a nenhuma pasta, como uma imagem.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral esquerda com três workspaces, um deles aberto com três checkouts e as abas deles, a seção Archived, dois Workers e a seção Usage" caption="Cada workspace lista as abas abaixo do repositório e do branch que elas usam." >}}

Uma marca de seleção indica a aba que você está vendo. O selo à direita de cada workspace indica quantas abas estão abertas nele. **No tabs** significa que ainda há um checkout fixado ou uma pasta fixada no workspace. **Empty** significa que não há abas abertas nem itens fixados.

| Para | Faça isto |
| --- | --- |
| Ir para um workspace | Clique no título dele |
| Ir para uma aba em qualquer workspace | Clique na aba |
| Mostrar a aba atual na barra lateral | Clique na mira ao lado de **Workspaces** |
| Mostrar outra aba da barra de abas na barra lateral | Clique com o botão direito na aba e escolha **Locate in Sidebar** |
| Renomear um workspace | Clique duas vezes no título dele |
| Abrir o menu de uma linha | Clique em **`⋯`** ou clique com o botão direito na linha |
| Ocultar os workspaces de que você não precisa agora | Escolha **Filter Workspaces** no menu de **Workspaces** e digite uma parte do título |
| Mudar a ordem | Escolha **Sort By** no menu de **Workspaces** |

Para colocar os workspaces na ordem que você quiser, mantenha **Sort By → Manual** e arraste uma linha. Não é possível arrastar uma linha para outra posição enquanto um filtro ou outra ordenação está ativa.

## Ver quais abas precisam de você {#see-which-tabs-need-you}

O LeapMux mostra uma lista de atualizações abaixo do título **Workspaces**. Ela abrange todos os seus workspaces que não estão arquivados, com os itens mais urgentes primeiro:

1. Agentes que esperam por uma permissão, por uma resposta ou pela aprovação de um plano.
2. Erros e terminais encerrados.
3. Turnos concluídos e nova atividade em terminais. Um turno é o trabalho de um agente desde a sua mensagem até a última resposta dele.

Clique em um item para ir até a aba dele ou pressione `⇧⌘A` / `Ctrl+Shift+A` para ir até o próximo. A lista mostra dois itens. Para ver o restante, clique em **Show N More**.

Uma solicitação permanece na lista até que você responda a ela ou o agente a cancele. Para remover outro tipo de item, clique em **×**. Quando a lista tem mais de dois itens, **Clear Done** remove todos os itens do terceiro grupo.

A lista não mostra um erro nem uma atualização de uma aba que está na sua tela. Ela também ignora [abas silenciadas e delegadas](/docs/workspace/tabs/#tab-notifications), exceto quando uma aba filha delegada aguarda uma solicitação de aprovação ou uma pergunta e a aba pai dela para ou permanece ociosa.

Para ocultar ou mostrar a lista, clique no sino ao lado de **Workspaces**. O sino desaparece quando a lista está vazia. Um sino riscado significa que o som de fim de turno está desativado.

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

Você também pode fixar um repositório ao criar um workspace para ele. Para isso, selecione **Pin this checkout** na caixa de diálogo.

{{< screenshot src="new-workspace-dialog" alt="Caixa de diálogo New Workspace com o título Rate limit middleware, o caminho de um repositório e a caixa de seleção Pin this checkout" caption="A caixa de diálogo mostra o caminho e a opção de fixar somente quando você escolheu um repositório no menu." >}}

## Arquivar ou excluir um workspace {#archive-or-delete-a-workspace}

Arquive um workspace quando quiser manter os históricos das conversas dele. Exclua-o quando não precisar deles.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes e terminais em execução | São encerrados | São encerrados |
| Abas, históricos das conversas e layout | São mantidos, somente leitura | São perdidos |
| Arquivos, branches e worktrees | Permanecem no disco | Permanecem no disco |
| Como reverter | **Unarchive** | Não é possível |

{{< callout type="warning" >}}
Não é possível desfazer a exclusão de um workspace.
{{< /callout >}}

1. Abra o menu **`⋯`** do workspace.
2. Escolha **Archive** ou **Delete**.
3. Confirme na caixa de diálogo.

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

O LeapMux reproduz o som de fim de turno somente na última janela que você usou. Cada aba do navegador e cada janela do aplicativo para desktop conta como uma janela, qualquer que seja o workspace que ela mostre. Para manter um dispositivo em silêncio, siga estas etapas nesse dispositivo:

1. Abra **Preferences → Notifications**.
2. Clique em **Account default** ao lado de **Turn-end sound** e escolha **Override on This Device**. Sem essa etapa, a sua próxima escolha se aplica a todos os seus dispositivos.
3. Escolha **None**.

## Se algo der errado {#if-something-goes-wrong}

### O LeapMux não confirmou o novo workspace {#leapmux-did-not-confirm-the-new-workspace}

A conexão com o Hub pode falhar enquanto o LeapMux cria um workspace. O workspace pode existir mesmo que a caixa de diálogo mostre um erro. Clique em **Retry Same Creation**. O LeapMux envia a mesma solicitação novamente, portanto você não fica com um segundo workspace.

Se o workspace for aberto sem um layout, clique em **Retry Load**.

### Um local fixado mostra um aviso {#a-pinned-location-shows-a-warning}

Passe o ponteiro sobre a linha para ver o caminho salvo e o motivo. Depois, use o menu da linha.

| Rótulo | Significado | O que fazer |
| --- | --- | --- |
| **Missing** | A pasta não está no caminho salvo. | Coloque a pasta de volta e escolha **Retry**. |
| **Inaccessible** | O LeapMux não consegue ler a pasta. | Corrija as permissões e escolha **Retry**. |
| **Replaced** | O caminho contém outra pasta ou outro repositório. | Abra uma aba nele, fixe a nova linha e desafixe a linha antiga. |

Quando o Worker está offline, **Offline** aparece à direita na linha da pasta ou do checkout que você fixou. Você ainda pode desafixar a pasta ou o checkout. Quando o Worker se reconectar, você poderá abrir uma aba nesse local novamente.

Se um workspace mostrar o botão **Retry Pin Change**, o Hub não confirmou a sua última ação de fixar ou desafixar. Clique no botão para enviá-la novamente.

### Um segundo dispositivo não mostra uma alteração {#a-second-device-does-not-show-a-change}

1. Verifique se os dois dispositivos usam o mesmo Hub e a mesma conta.
2. Verifique se os dois dispositivos mostram o mesmo workspace.
3. Recarregue a página ou reinicie o LeapMux Desktop no dispositivo que mostra o estado antigo.

## Páginas relacionadas {#related}

- [Abas](/docs/workspace/tabs/): feche, reabra e mova as abas de um workspace.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): dê a cada agente uma cópia própria do repositório.
- [Comandos de workspaces e abas](/docs/reference/commands/workspaces-and-tabs/): crie, arquive e exporte workspaces a partir de um script.
