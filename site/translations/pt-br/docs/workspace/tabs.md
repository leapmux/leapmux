---
title: "Abas"
description: "Alterne entre as abas de um workspace, renomeie, feche, reabra e mova abas e encontre uma aba que desapareceu."
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

Uma aba mostra um item, como uma conversa com um agente ou um arquivo. Esta página mostra como alternar entre as abas de um workspace e como fechá-las, reabri-las e movê-las. Para iniciar uma nova, consulte [Abrir uma aba](/docs/workspace/open-a-tab/).

As abas ficam em tiles. Um tile é uma área retangular da janela com a própria barra de abas e mostra uma aba por vez. Para ver várias abas ao mesmo tempo, [divida o tile](/docs/workspace/layout/).

## Tipos de aba {#types-of-tabs}

| Tipo | O que mostra |
| --- | --- |
| Agente | [Uma conversa com um agente de programação](/docs/agents/chat/) |
| Terminal | [Um shell](/docs/workspace/terminals/) |
| Navegador | [Uma página da web interativa que você e seus agentes usam](/docs/workspace/browser/) |
| Computer | [Uma área de trabalho que você e seus agentes usam](/docs/workspace/computer/) |
| Arquivo | [Um arquivo ou o diff dele no Git, somente leitura](/docs/workspace/files-and-diffs/) |
| Imagem | Uma imagem da resposta de um agente |
| Artefato | [Uma versão de um relatório, de um diagrama ou de um arquivo](/docs/workspace/artifacts/) |
| Artifact Group (grupo de artefatos) | [Uma pasta de artefatos relacionados](/docs/workspace/artifact-groups/) |
| Artifacts Library | [Todos os seus artefatos](/docs/workspace/artifacts/) |
| Uso (Usage) | [Tokens, custos e limites](/docs/agents/usage/). Um workspace tem no máximo uma dessas abas. |
| Chats paralelos (Side Chats) | [Suas perguntas à parte das conversas com seus agentes](/docs/agents/side-chats/#find-a-side-chat-again). Um workspace tem no máximo uma dessas abas. |
| Memória (Memory) | [Entradas, instruções e funções da memória compartilhada](/docs/workspace/shared-memory/). Um workspace tem no máximo uma dessas abas. |
| Automação (Automation) | [Execuções, configuração e versões de uma automação salva](/docs/automations/runs/) |
| Tentativa anterior (Previous Attempt) | [A conversa anterior à troca de agente, em modo somente leitura](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Visão geral (Overview) | [Trabalho em andamento e atividade recente](/docs/workspace/attention/#open-overview). Um workspace tem no máximo uma dessas abas. |
| Pesquisa (Search) | [Uma pesquisa e os resultados dela](/docs/workspace/search/#compare-searches). Você pode comparar várias pesquisas em tiles diferentes. |

O LeapMux abre [Preferências](/docs/preferences/settings/) em uma aba da janela atual. Em telas largas, quando você muda de workspace, a aba continua ao lado do novo workspace.

## Alternar entre abas {#switch-between-tabs}

- **No mesmo tile:** Clique na aba. As teclas `⇧⌘[` e `⇧⌘]` / `Ctrl+Shift+[` e `Ctrl+Shift+]` levam à aba anterior e à próxima. No LeapMux Desktop, `Ctrl+Shift+Tab` e `Ctrl+Tab` fazem o mesmo.
- **Voltar e avançar no histórico:** Pressione `⌘[` e `⌘]` no macOS, ou `Alt+←` e `Alt+→` no Windows e no Linux, ou use **Go Back** e **Go Forward** na barra de título. Consulte [Voltar e avançar](#navigate-back-and-forward).
- **Em outro tile ou workspace:** Clique na aba na barra lateral esquerda.
- **No celular:** Toque no nome da aba atual, na parte superior, para ver as abas deste tile. Para uma aba de outro tile, abra a barra lateral esquerda.

Quando uma barra de abas tem mais abas do que cabem nela, role-a com a roda do mouse.

A aba selecionada aparece sublinhada na barra de abas. Uma marca de seleção indica a aba atual na barra lateral e na lista de abas do celular.

Um ponto em uma aba marca algo que você ainda não viu. O ponto desaparece quando você abre a aba.

Um script ou um agente pode [mostrar um status na própria aba](/docs/cli/inside-a-tab/). Quando o script ou o agente informa uma porcentagem, o selo se preenche à medida que o trabalho avança. No celular, toque no nome da aba para ver a porcentagem indicada pelo anel.

Passe o ponteiro sobre o título de uma aba ou sobre o selo de status para ver o título completo, o status e o progresso. Você também pode ver se a aba está fixada e quantas abas filhas diretas ela tem.

Em uma aba de agente, passe o ponteiro sobre o ícone, o título ou o selo de status na barra de abas, na lista de abas ou na barra lateral. **Agent Info** mostra os detalhes da sessão e o selo de status, se houver, sem trocar de aba. Para copiar um valor, mova o ponteiro para o cartão e clique no botão de cópia ao lado do valor.

Quando uma [aba filha](/docs/workspace/open-a-tab/#open-a-child-tab) usa um checkout ou uma pasta diferente do que a aba pai usa, a barra lateral mostra um ícone de branch ou de pasta antes do título da aba filha. Passe o ponteiro sobre o ícone para ver o local. Se o workspace não estiver arquivado, clique no ícone para abrir o menu desse local.

## Voltar e avançar {#navigate-back-and-forward}

O LeapMux mantém um histórico para voltar e avançar pelos locais que você visita em workspaces, abas e visualizações dentro das abas.

### Voltar e avançar um passo por vez {#step-back-and-forward}

- **Teclado:** Pressione `⌘[` e `⌘]` no macOS, ou `Alt+←` e `Alt+→` no Windows e no Linux. No macOS, `⌘←` e `⌘→` também voltam e avançam fora de campos de texto, editores e terminais, e `⌃-` e `⌃⇧-` funcionam em qualquer lugar. As teclas físicas `BrowserBack` e `BrowserForward` funcionam em qualquer lugar, exceto quando o LeapMux roda no Firefox.
- **Mouse:** Clique nos botões laterais de voltar e avançar do mouse.
- **Barra de título e menu:** Clique em **Go Back** e **Go Forward** na barra de título. No LeapMux Desktop no macOS, o menu **Go** na barra de menus contém os mesmos comandos.
- **No celular:** Abra o menu superior esquerdo para acessar **Go Back**, **Go Forward** e **Navigation History…**, ou use as setas **Go Back** e **Go Forward** na parte superior da lista de abas.

### Ir para um local anterior {#jump-to-an-earlier-place}

Clique com o botão direito em **Go Back** ou **Go Forward** na barra de título, ou mantenha um desses botões pressionado, para abrir **Navigation History**; em seguida, clique em qualquer visita para ir diretamente até ela. As visitas seguintes aparecem acima do divisor, a visita atual tem uma marca de seleção e as visitas mais antigas aparecem abaixo. Quando a lista tem mais de 8 visitas, um campo de filtro aparece na parte superior.

{{< screenshot src="navigation-history-popover" alt="Barra de título com as setas Go Back e Go Forward ao lado da lista aberta Navigation History, mostrando Test shell acima do divisor, backoff.go com as linhas L12-L16 marcado como atual, e Check retries e Telemetry abaixo." caption="Clique com o botão direito em Go Back ou Go Forward na barra de título, ou mantenha um desses botões pressionado, para ir a qualquer visita recente." >}}

Você também pode abrir a [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⌘K` / `Ctrl+K` ou `Shift` duas vezes) e escolher uma entrada em **Navigation History**, logo abaixo dos itens que precisam da sua atenção. Para abrir a lista **Navigation History** pelo teclado, atribua uma tecla a **Show Navigation History…** em **Preferences → Keyboard Shortcuts**.

{{< screenshot src="command-palette-navigation-history" alt="Paleta de comandos exibindo a seção Navigation History na parte superior, com backoff.go em Payments #L12-L16 destacado, seguido por Check retries e Telemetry, acima de Workspaces and tabs e Commands." caption="As visitas recentes aparecem na parte superior da paleta de comandos com o respectivo workspace e o local dentro da aba." >}}

### O que o histórico restaura {#what-history-restores}

- **Workspaces, abas e rascunhos:** Voltar ou avançar alterna entre workspaces, abre rascunhos e coloca em foco a aba que você visitou. Quando a aba de destino já está visível em outro tile dividido, o LeapMux coloca esse tile em foco e mostra um breve contorno de destaque ao redor dele.
- **Locais dentro das abas:** O histórico restaura o ponto em que você estava dentro de uma aba, incluindo posições de rolagem e saltos em chats, locais em arquivos (caminhos, linhas selecionadas, diffs e posições de rolagem), arquivos de grupos de artefatos, visualizações de uso e o chat paralelo selecionado. Para voltar apenas ao ponto em que você começou a saltar no chat atual, use **Go Back in Chat** (`⌥⌘B` / `Ctrl+Alt+B`).
- **Abas de navegador:** Enquanto uma [aba de navegador](/docs/workspace/browser/) está em foco, voltar ou avançar percorre primeiro o histórico da própria página da web. Quando a página chega ao início ou ao fim desse histórico, o próximo passo continua pelo seu histórico do LeapMux.

### Local em cada janela {#local-to-each-window}

O histórico de navegação permanece local em cada janela e em cada perfil de navegador web e não é sincronizado entre dispositivos. O LeapMux mantém até 100 visitas em memória e salva as últimas 50 visitas entre recarregamentos da página dessa janela.

## Notificações de abas {#tab-notifications}

Clique com o botão direito em uma aba de agente ou de terminal e abra **Notifications** para escolher como o LeapMux alerta você sobre essa aba:

- **Normal:** Mostra o ponto de conteúdo não lido, a [lista de atualizações](/docs/workspace/attention/) e os alertas na área de trabalho para terminais, além de reproduzir o som de fim de turno. As abas que você abre no aplicativo começam nesse modo, inclusive as abas filhas.
- **Delegated to Parent:** Disponível em uma [aba filha](/docs/workspace/open-a-tab/#open-a-child-tab). Suprime o ponto de conteúdo não lido, a lista de atualizações, o som de fim de turno e os alertas na área de trabalho para terminais enquanto a aba pai está ativa. Se a aba filha aguardar uma solicitação de aprovação ou uma pergunta e a aba pai parar ou permanecer ociosa, o LeapMux exibe a solicitação ou a pergunta para você. Enviar uma mensagem ou digitar na aba faz com que ela volte para **Normal**. Mover a aba para o nível superior ou para outro workspace sem a aba pai também altera o modo da aba filha para **Normal**.
- **Muted:** Suprime todas as notificações da aba, inclusive solicitações de aprovação e mensagens de `leapmux notify` enviadas por essa aba, até que você mude o modo novamente. Um [cartão de revisão ou uma pergunta sobre a memória compartilhada, as funções ou os padrões de inicialização](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults) e uma [execução de automação](/docs/automations/runs/#notifications-and-attention) em espera continuam aparecendo na lista, porque somente você pode revisá-los ou responder a eles.

Uma aba silenciada mostra um sino riscado ao lado do título dela na barra lateral e na barra de abas. Uma aba delegada mostra uma seta de retorno ao lado do título dela.

## Renomear uma aba {#rename-a-tab}

Clique duas vezes em uma aba de agente ou de terminal, digite um nome e pressione `Enter`. As outras abas recebem o nome do que mostram, portanto não é possível renomeá-las.

Uma nova aba de agente tem um nome gerado, como `Agent Gabe`. Quando o agente salva um plano, a aba recebe o título do plano. O LeapMux nunca muda um nome que você digitou.

## Fixar uma aba {#pin-a-tab}

Fixe uma aba para mantê-la no início da lista e protegê-la contra fechamento. Clique com o botão direito na aba na barra de abas ou na barra lateral esquerda e escolha **Pin Tab**. Você também pode definir uma tecla para **Toggle Pin Tab** em **Preferences → Keyboard Shortcuts**.

- **Ordem:** Na ordem manual, fixar uma aba a coloca por último entre as abas fixadas do mesmo nível. Uma ordenação automática continua valendo dentro de cada conjunto de abas.
- **Tiles estreitos:** Os tiles normais mantêm o título completo da aba ao lado do ícone de alfinete. Os tiles estreitos que exibem apenas ícones mostram tanto o ícone da aba quanto o ícone de alfinete.
- **Proteção contra fechamento:** As abas fixadas ocultam **×**, ignoram o clique do botão do meio e `Delete`, e desativam **Close** no menu da aba. O LeapMux também se recusa a fechar uma aba pai, um tile, uma janela flutuante ou uma worktree enquanto houver alguma aba fixada neles, e a [limpeza automática de automações](/docs/automations/runs/#cleanup-of-old-runs) mantém uma execução cuja aba esteja fixada. **Close All Viewers** pula abas de visualização fixadas. Quando você exclui um workspace, as abas fixadas dele também são fechadas.
- **Mover abas:** Use **Move to Tile**, arraste a linha da barra lateral para outro workspace ou escolha **Move Tabs** ao fechar um tile. A aba continua fixada no novo tile.

Para desafixar uma aba, clique com o botão direito nela e escolha **Unpin Tab**, ou pressione sua tecla para **Toggle Pin Tab**. Você pode fechar a aba novamente. Na ordem manual, ela vai para o início das abas não fixadas.

Não é possível fixar nem desafixar uma aba de um workspace arquivado. Primeiro, desarquive o workspace.

## Fechar uma aba {#close-a-tab}

Clique em **×** na aba ou clique nela com o botão do meio. Você também pode pressionar `⌘W` / `Ctrl+W`, mas um navegador web pode usar esse atalho para fechar a própria página.

Quando a aba é fechada, o agente ou o shell dela é encerrado. Seus arquivos permanecem no disco. A área de trabalho virtual de uma aba de Computer é encerrada com a aba. Os aplicativos dela também são encerrados, e você perde o trabalho não salvo neles.

O LeapMux pergunta antes nestes casos:

| Caixa de diálogo | Quando ela é aberta |
| --- | --- |
| **Close Tab** | O agente ainda está trabalhando, ou o terminal ainda está rodando um programa. Ou uma aba de Computer tem uma área de trabalho virtual ou uma gravação. |
| **Close Last Tab** | A aba é a última de uma worktree ou de um branch com trabalho que você pode perder. Consulte [Fechar a última aba de um checkout](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close Tabs** | A aba tem [abas filhas](/docs/workspace/open-a-tab/#open-a-child-tab), ou você fecha um tile que tem abas. |

{{< screenshot src="busy-tab-close-dialog" alt="Caixa de diálogo Close Tab com o texto This agent is still working. Closing the tab stops it. e os botões Cancel e Close Anyway" caption="O LeapMux pergunta antes de encerrar um agente que está trabalhando." >}}

Nas duas primeiras caixas de diálogo, **Close Anyway** exige um segundo clique, para que você não feche uma aba por engano.

Não é possível fechar uma aba de um workspace arquivado. Primeiro, desarquive o workspace.

## Reabrir uma aba fechada {#reopen-a-closed-tab}

Use uma destas formas para reabrir a última aba que você fechou:

- Abra o menu da seta na barra de abas e escolha **Reopen Closed Tab**.
- Clique com o botão direito em uma aba e escolha **Reopen Closed Tab**.
- Pressione `⇧⌘T` / `Ctrl+Shift+T`. Em um navegador web, use um dos menus, porque o navegador reserva esse atalho para si.
- Clique em **Undo** na mensagem que aparece por 5 segundos depois que você fecha uma aba. O LeapMux mostra essa mensagem somente quando fecha a aba sem abrir uma caixa de diálogo.

Repita a ação para reabrir a aba que você fechou antes dessa. Cada navegador mantém a própria lista: as últimas 20 abas fechadas de cada workspace, por até 30 dias.

| Aba fechada | O que você recupera |
| --- | --- |
| Agente | A conversa, na mesma pasta |
| Agente de uma [execução de automação](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends) que terminou | A conversa. O programa do agente inicia quando você envia uma mensagem. |
| Agente sem uma conversa | Um rascunho com as mesmas configurações |
| Terminal | Um novo shell na mesma pasta, sem a saída antiga |
| Navegador | O mesmo endereço |
| Arquivo, imagem ou artefato | A mesma visualização |
| Grupo de artefatos | A galeria do grupo |
| Memória ou visão geral | A visualização com a seleção inicial |
| Automação | As execuções da automação salva |
| Tentativa anterior | A mesma conversa, se ainda estiver disponível |
| Pesquisa | Uma nova pesquisa com a consulta em branco |
| Aba pai com as abas filhas | Todas elas, no mesmo grupo |

O LeapMux não pode reabrir uma aba enquanto a máquina dela está offline. A lista não contém uma aba cuja worktree você excluiu junto com ela.

## Mover uma aba {#move-a-tab}

A barra lateral define a ordem. Leia a lista de cima para baixo, inclusive as abas filhas de grupos recolhidos. Cada tile mostra as próprias abas nessa ordem, com todas as abas fixadas primeiro. Por isso, uma aba filha fixada pode aparecer antes da aba pai na barra de abas. A lista no celular usa a mesma ordem.

Os rascunhos permanecem ao lado das abas a partir das quais você os abriu. Eles não têm linha na barra lateral. Quando um rascunho abre uma aba, a nova aba ganha a própria linha na barra lateral.

| Para | Faça isto |
| --- | --- |
| Mudar a ordem | [Escolha Manual para Tabs](/docs/workspace/workspaces/#arrange-the-rows). Arraste uma linha da barra lateral até a borda superior ou inferior de outra linha abaixo da mesma aba pai ou no mesmo local. Mantenha as abas fixadas e as não fixadas separadas. |
| Mover uma aba pai e as abas filhas dela na lista | Arraste a aba pai. A linha de inserção depois de outra aba pai aparece abaixo de todas as abas filhas dessa outra aba pai. |
| Transformar uma aba em aba filha | Solte a aba sobre o meio de um agente ou de um terminal quando vir **Make Child of** seguido do título. |
| Mover para outro tile ou outra janela flutuante | Clique com o botão direito na aba, escolha **Move to Tile** e selecione um destino pela posição e pela aba atual dele. Para adicionar um destino, [divida um tile](/docs/workspace/layout/) primeiro. A ordem na barra lateral continua a mesma. |
| Mover para outro workspace | Arraste a linha da barra lateral sobre esse workspace. Depois, verifique os vínculos de aba pai. |

No celular, toque na aba atual na parte superior e escolha **Arrange in Sidebar**. Arraste pela alça à direita. Mantenha uma aba pressionada para abrir o menu dela. No teclado, coloque o foco em uma linha da barra lateral e pressione `⌥↑` ou `⌥↓` / `Alt+↑` ou `Alt+↓`. Pressione `Esc` para cancelar o arraste.

### Mover um checkout para um workspace próprio {#move-a-checkout-to-its-own-workspace}

Dê a um checkout um workspace próprio quando um mesmo workspace reúne dois trabalhos diferentes. Abra o menu **`⋯`** do checkout na barra lateral e escolha uma destas opções:

- **Move Checkout to New Workspace** move todas as abas do checkout para um novo workspace e abre esse workspace. O título é o nome do branch, ou o nome da pasta do repositório quando o checkout está no branch padrão ou não está em nenhum branch.
- **Archive Checkout Tabs…** também move as abas e, em seguida, arquiva o novo workspace. Os agentes e os terminais dessas abas são encerrados.

O menu tem esses comandos somente quando o workspace também tem abas em outro local. Se o LeapMux não conseguir mover uma aba, uma mensagem informa quantas abas não foram movidas. Nesse caso, o novo workspace é aberto, e o LeapMux não o arquiva.

Na linha de comando, `leapmux workspace move-checkout <workspace> <path>` move as abas de um checkout. Para arquivar o novo workspace, acrescente `--archive`.

## Se algo der errado {#if-something-goes-wrong}

### A ordem mudou {#the-order-changed}

O LeapMux mostra a movimentação antes que o Hub a confirme. Se o Hub recusar uma movimentação, o LeapMux restaura a ordem e mantém as movimentações posteriores que ainda se aplicam. Se você vir “The order changed” (a ordem mudou), verifique as linhas e mova a aba novamente.

Se o Hub não confirmou uma movimentação, verifique a ordem atual antes de tentar novamente. Se a movimentação for de um checkout, verifique os dois workspaces e os vínculos de aba pai. O LeapMux deixa o novo workspace aberto quando não consegue confirmar todas as alterações.

Você pode continuar editando um rascunho enquanto o LeapMux verifica o tile dele (consulte [Rascunhos](/docs/workspace/open-a-tab/#drafts)).

### Um local não tem alça de arrastar {#a-location-has-no-grip}

O seu dispositivo pede ao Worker, pelo canal criptografado, que identifique cada checkout ou pasta. O Hub armazena a ordem por ID e não precisa dos caminhos. Se o Worker estiver offline, você pode mover apenas os locais que este dispositivo já conhece. Inicie o Worker para identificar os outros. Para um item fixado que continua mostrando um aviso, consulte [Um local fixado mostra um aviso](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning).

### Uma aba desapareceu {#a-tab-is-gone}

Verifique estas causas nesta ordem:

1. **A aba está em outro workspace.** Procure-a abaixo dos outros workspaces na barra lateral esquerda.
2. **A aba está em outro tile ou em uma janela flutuante.** Clique na linha da aba na barra lateral para ir até ela.
3. **Você fechou a aba.** Escolha **Reopen Closed Tab** no dispositivo em que você a fechou. Se um agente ou um script fechou a aba, ela não está na lista. Inicie um novo agente na mesma pasta e [retome a sessão da aba fechada](/docs/agents/restart-and-fork/).
4. **O workspace está arquivado.** Procure o workspace na seção **Archived** e desarquive-o.

### A máquina de uma aba está offline {#the-machine-of-a-tab-is-offline}

Você pode fechar a aba. Nesse caso, o LeapMux não pergunta nada, porque não consegue verificar o agente nem os arquivos. O agente ou o shell é encerrado quando a máquina se conecta novamente.

## Páginas relacionadas {#related}

- [Tiles e janelas flutuantes](/docs/workspace/layout/): veja várias abas ao mesmo tempo.
- [Abrir uma aba](/docs/workspace/open-a-tab/): o launcher, a pasta de uma nova aba, abas filhas e rascunhos.
- [Comandos de workspaces e abas](/docs/reference/commands/workspaces-and-tabs/): mova e feche abas a partir de um script.
