---
title: "Atalhos de teclado"
description: "Os atalhos do LeapMux para macOS, Windows e Linux, as teclas que um navegador da web reserva para si, as teclas de envio e como mudar um atalho."
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

Esta página lista os atalhos de teclado do LeapMux e mostra como mudá-los. No LeapMux, um botão ou um item de menu também mostra o atalho atual.

## Aprenda estes primeiro {#learn-these-first}

| Para fazer isto | macOS | Windows / Linux |
| --- | --- | --- |
| Abrir um novo agente | `⌘N` | `Ctrl+N` |
| Abrir um novo terminal | `⌘T` | `Ctrl+T` |
| Abrir ou fechar um shell rápido sobre qualquer aba | ``⌃` `` | ``Ctrl+` `` |
| Ir para a próxima aba que precisa de você | `⌘J` | `Ctrl+J` |
| Pesquisar abas, arquivos e comandos | `⌘K` | `Ctrl+K` |
| Enviar uma mensagem, mesmo enquanto o agente trabalha | `⌘Enter` | `Ctrl+Enter` |
| Dividir o tile em duas colunas | `⇧⌘\` | `Ctrl+Shift+\` |

No macOS, `⌘` é Command, `⇧` é Shift, `⌥` é Option e `⌃` é Control.

## Teclas que um navegador da web reserva para si {#keys-that-a-web-browser-keeps-for-itself}

Quando você usa o LeapMux em um navegador da web, o navegador processa algumas teclas e nunca as repassa ao LeapMux. As teclas exatas dependem do navegador. O Chrome e o Edge reservam todas estas:

| Tecla | O que o navegador faz | O que usar no LeapMux |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | Abre uma janela do navegador | O botão **New Agent** na barra de abas |
| `⌘T` / `Ctrl+T` | Abre uma aba do navegador | O botão **New Terminal** na barra de abas |
| `⌘W` / `Ctrl+W` | Fecha a aba do navegador que mostra o LeapMux | O **×** na aba do LeapMux |
| `⇧⌘T` / `Ctrl+Shift+T` | Reabre uma aba do navegador | **Reopen Closed Tab** no menu do botão direito de uma aba |
| `⇧⌘N` / `Ctrl+Shift+N` | Abre uma janela anônima | **Reopen Closed Tab** no menu do botão direito de uma aba |
| `Ctrl+PageUp`, `Ctrl+PageDown` (Windows e Linux) | Muda para outra aba do navegador | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

Para ter todos os atalhos, escolha uma destas formas:

- Use o LeapMux Desktop.
- No Chrome ou no Edge, instale o LeapMux como um aplicativo pelo menu do navegador. O navegador repassa essas teclas ao LeapMux na janela de um aplicativo instalado.
- [Atribua outra tecla ao comando](#change-a-shortcut).

## Encontrar qualquer coisa com a paleta de comandos {#find-anything-with-the-command-palette}

A paleta de comandos é um único campo de pesquisa para tudo o que você pode abrir. Pressione `⌘K` / `Ctrl+K` ou pressione `Shift` duas vezes rapidamente. Esse atalho tem prioridade mesmo em um terminal ou em uma aba de navegador. No terminal, você também pode pressionar Shift duas vezes.

Digite algumas letras, selecione uma entrada com `↑` e `↓` e pressione `Enter`. A paleta pesquisa o seguinte:

- As solicitações de aprovação e as perguntas que esperam por você, em todos os workspaces. Uma entrada abre a aba e mostra a solicitação, mas nunca responde a ela.
- O seu histórico de navegação recente, logo abaixo das solicitações que precisam de você.
- Os seus workspaces e as suas abas abertas, inclusive as que vêm depois da nona aba.
- Os arquivos que o branch ativo altera.
- As entradas da [memória compartilhada](/docs/workspace/shared-memory/), depois que você digita pelo menos uma palavra.
- As skills e os comandos do agente de destino.
- As [configurações](/docs/agents/chat/#change-the-settings-during-a-session) do agente ou rascunho de destino, depois que você digita pelo menos uma letra. `opus` ou `xhigh` encontra a própria opção. `model` encontra **Switch Model…**, que abre a lista dos modelos. Pressione `Esc` para voltar dessa lista à pesquisa.
- Os comandos do LeapMux. Uma entrada também mostra o atalho do respectivo comando.

Comece a pesquisa com um prefixo para filtrar a lista:

- `/` pesquisa apenas skills, comandos e configurações do agente de destino. Clique em **Change…** para escolher outro agente de destino ou rascunho. Pressione `Enter` para preparar uma skill no composer, ou pressione `⌘Enter` / `Ctrl+Enter` (ou clique em **Run**) para rodá-la ou enfileirá-la imediatamente. Comandos integrados, como `/compact` e `/clear`, rodam imediatamente com `Enter` quando o agente ativo está ocioso e o composer dele está vazio.
- `>` pesquisa apenas comandos do LeapMux e configurações do agente de destino.
- `@` pesquisa apenas workspaces, abas, memória compartilhada e arquivos alterados do branch.

Se outra ferramenta usa dois toques em `Shift`, abra **Preferences → Keyboard Shortcuts** e desative **Open the command palette with Shift Shift**. Essa mudança vale somente para o dispositivo que você usa agora.

## Enviar uma mensagem {#send-a-message}

O composer é a caixa de mensagem abaixo de um chat. Com as configurações padrão, ele usa estas teclas:

| Tecla | O que faz |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | Envia a mensagem. Enquanto o agente trabalha, a mensagem vai para o turno em andamento. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | Envia a mensagem para a fila. O agente a lê depois do turno em andamento. |
| `Enter` | Inicia uma nova linha. |

Duas opções no menu **+** do composer mudam essas teclas. A primeira é **Send with ⌘⏎** no macOS e **Send with Ctrl+⏎** no Windows e no Linux. A segunda é **Send and Steer**, que decide se a tecla principal envia para o turno em andamento.

| Send with ⌘⏎ | Send and Steer | Para o turno em andamento | Para a fila | Nova linha |
| --- | --- | --- | --- | --- |
| Ativada | Ativada | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| Ativada | Desativada | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| Desativada | Ativada | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| Desativada | Desativada | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

O botão **Send** faz o mesmo que a tecla principal.

Às vezes, um agente não pode ler uma mensagem durante o turno. Nesse caso, enquanto **Send and Steer** está ativada, a mensagem espera na fila. Enquanto está desativada, a combinação com `⌥` / `Alt` faz o mesmo que [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer), e o agente lê a mensagem em seguida.

### Enviar agora uma mensagem em espera {#send-a-waiting-message-now}

Enquanto o composer está vazio, `⌘Enter` / `Ctrl+Enter` atua sobre a fila. A combinação retoma uma fila pausada. Ela também envia uma mensagem para o turno em andamento: a primeira mensagem que o agente pode receber agora. Se essa mensagem mostrar [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) em vez de **Steer**, a combinação faz o mesmo que esse botão.

Quando a fila espera que você faça login no agente novamente, a mesma combinação abre a caixa de diálogo **Recover Login**. Ela não confirma nada nessa caixa de diálogo.

## Todos os atalhos padrão {#all-default-shortcuts}

As ações listadas em **Preferences → Keyboard Shortcuts** aparecem com o mesmo nome aqui. “Unbound” significa que a ação não tem nenhuma tecla até você atribuir uma.

{{< table-filter placeholder="Filtrar atalhos por ação, tecla ou seção..." class="lm-table-filter--shortcuts" >}}

### Aplicativo e workspaces {#app-and-workspaces}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | No Windows e no Linux, um terminal em foco recebe essa combinação no lugar do LeapMux. |
| Command Palette | `⌘K` | `Ctrl+K` | [Pesquisa abas, arquivos e comandos](#find-anything-with-the-command-palette). `Shift` duas vezes faz o mesmo. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | Abre a [pesquisa global](/docs/workspace/search/). No Windows e no Linux, um terminal em foco usa `Ctrl+Shift+F` para localizar no terminal. Um launcher ampliável usa essa combinação para alternar a visualização ampliada. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | Abre a [barra Find](/docs/workspace/search/#find-inside-one-tab) no chat, arquivo, artefato ou terminal ativo. No Windows e no Linux, um terminal em foco recebe `Ctrl+F` no lugar do LeapMux. |
| Next Search Result | `F4` | `F4` | Vai para o próximo resultado na pesquisa global. |
| Previous Search Result | `⇧F4` | `Shift+F4` | Vai para o resultado anterior na pesquisa global. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | Abre o launcher. A primeira aba cria o workspace. |
| New Scratch Agent | Unbound | Unbound | Abre o launcher com uma [pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project). |
| New Scratch Terminal | Unbound | Unbound | Faz o mesmo para um terminal. |
| New Automation… | Unbound | Unbound | Abre o formulário para criar uma nova [automação](/docs/automations/). |
| Open Side Chats | Unbound | Unbound | Abre a lista dos seus [chats paralelos](/docs/agents/side-chats/#find-a-side-chat-again). |
| Open Memory | Unbound | Unbound | Abre a [memória compartilhada](/docs/workspace/shared-memory/). |
| Fechar um menu, uma pesquisa ou uma caixa de diálogo | `Esc` | `Esc` | Fecha um deles por vez. Você não pode mudar esta tecla. |

### Abas {#tabs}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Abre o launcher com [a pasta da aba atual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). |
| New Terminal | `⌘T` | `Ctrl+T` | Faz o mesmo para um terminal. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Abre o formulário de uma nova aba de navegador. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | Abre o formulário de uma nova [aba de Computer](/docs/workspace/computer/). |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` ou `⇧⌘N` | `Ctrl+Shift+T` ou `Ctrl+Shift+N` | |
| Switch to Tab 1 a 9 | De `⌘1` a `⌘9` | De `Ctrl+1` a `Ctrl+9` ou de `Alt+1` a `Alt+9` | Conta as abas na ordem exibida no tile em foco, inclusive os rascunhos. Os dígitos do teclado numérico não funcionam aqui. |
| Previous Tab | `⇧⌘[` ou `⌘PageUp` | `Ctrl+Shift+[` ou `Ctrl+PageUp` | No LeapMux Desktop, `Ctrl+Shift+Tab` também vai para a aba anterior. |
| Next Tab | `⇧⌘]` ou `⌘PageDown` | `Ctrl+Shift+]` ou `Ctrl+PageDown` | No LeapMux Desktop, `Ctrl+Tab` também vai para a próxima aba. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | Pesquisa em todos os workspaces. As perguntas e as solicitações de aprovação vêm primeiro. No Windows ou no Linux, se o terminal estiver em foco, pressione `Ctrl+Shift+J`. |
| Toggle Floating Tab | Unbound | Unbound | Move a aba para uma janela flutuante ou de volta para a janela principal. |
| Locate Active Tab | Unbound | Unbound | Mostra a aba atual na barra lateral. |
| Toggle Pin Tab | Unbound | Unbound | Fixa ou desafixa a aba ativa. |

### Navegação {#navigation}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-` ou `BrowserBack` | `Alt+←` ou `BrowserBack` | Volta pelas abas, pelos workspaces e pelos locais dentro de abas que você visitou. No macOS, `⌘←` funciona fora de campos de texto, editores e terminais. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-` ou `BrowserForward` | `Alt+→` ou `BrowserForward` | Avança pelo histórico de navegação. No macOS, `⌘→` funciona fora de campos de texto, editores e terminais. |
| Show Navigation History… | Unbound | Unbound | Abre a lista do histórico de navegação. Para abri-la com o mouse, clique com o botão direito em **Go Back** ou **Go Forward** na barra de título, ou mantenha um desses botões pressionado. |

`BrowserBack` e `BrowserForward` funcionam em qualquer lugar, exceto quando o LeapMux roda no Firefox. Os botões de voltar e avançar do mouse funcionam em todas as plataformas. No Windows e no Linux, `Ctrl+[` e `Ctrl+]` são repassados a um terminal em foco. Consulte [Voltar e avançar](/docs/workspace/tabs/#navigate-back-and-forward) para saber o que o histórico de navegação restaura.

### Launcher {#launcher}

Estas teclas funcionam no launcher, o formulário que abre um agente, um terminal, uma aba de navegador ou uma aba de Computer.

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Abrir a aba | `⌘Enter` | `Ctrl+Enter` | |
| Abrir a aba e manter o launcher aberto | `⌥⌘Enter` | `Ctrl+Alt+Enter` | Para agentes e terminais. A aba é aberta em segundo plano. |
| Iniciar uma nova linha no primeiro comando de um terminal | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` ou `F5` | `Ctrl+R` ou `F5` | Atualiza as máquinas, os agentes, os modelos, os branches e os arquivos. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Aumenta o launcher de um tile pequeno. |
| Fechar o launcher | `Esc` | `Esc` | Se você tiver digitado algo, o LeapMux mostra **Undo** por alguns segundos. |

### Layout e visualização {#layout-and-view}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Cria duas linhas. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Cria duas colunas. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | Mostra os agentes em atividade, os itens que precisam da sua atenção e o resumo da atividade recente. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | Para abas de agente e de terminal. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | Para abas de agente e de terminal. |

### Barra de abas e lista de workspaces {#tab-bar-and-workspace-list}

Estas teclas funcionam enquanto a barra de abas ou uma linha da barra lateral esquerda está em foco. Você não pode mudá-las.

| Onde está o foco | Tecla | O que faz |
| --- | --- | --- |
| Uma aba | `←`, `→`, `Home`, `End` | Move o foco para outra aba. `Enter` abre essa aba. |
| Uma aba | `Delete` | Fecha a aba. |
| Um workspace | `Space`, `→`, `←` | Abre ou fecha a lista de abas dele. |
| Um workspace, um checkout, uma pasta ou uma aba na barra lateral | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | Move a linha uma posição para cima ou para baixo na [ordem manual](/docs/workspace/workspaces/#arrange-the-rows). |
| Um workspace | `F2` | Renomeia o workspace. |
| Um workspace | `Shift+F10` | Abre o menu do workspace. |

### Arquivos {#files}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` ou `F5` | `Ctrl+R` ou `F5` | Uma aba de navegador em foco recebe essas teclas no lugar do LeapMux. Um terminal em foco recebe `F5` e, no Windows e no Linux, também `Ctrl+R`. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Mostra ou oculta os arquivos que começam com um ponto. |

### Chat {#chat}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | Abre o [seletor](/docs/agents/chat/#send-a-message) em um chat ou rascunho de agente. Você também pode escolher **Insert Emoji** na paleta de comandos ou selecionar `/emoji` no preenchimento automático de comandos de barra. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | Abre o mesmo seletor em **Unicode**. Você também pode escolher **Insert Unicode Character** na paleta de comandos ou selecionar `/unicode` no preenchimento automático de comandos de barra. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Somente enquanto o composer está vazio. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | Um turno que espera por você, que foi interrompido ou que falhou. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Volta ao ponto em que você estava antes de começar a saltar pelo chat. |
| Send Message | Unbound | Unbound | Acrescenta mais uma tecla que envia uma mensagem. |

### Terminal {#terminal}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Usa Control também no macOS, porque o macOS usa ``⌘` `` para mudar de janela. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | Abre a barra Find do terminal. No Windows e no Linux, `Ctrl+F` continua com o shell. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | Envia `Ctrl+K` ao programa que roda no terminal. No macOS, pressione `Ctrl+K` diretamente. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### Abas de navegador {#browser-tabs}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Inicia ou encerra o seletor de elementos em uma aba de navegador em foco. |

### Abas de Computer {#computer-tabs}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | Inicia ou encerra o Point & Ask em uma [aba de Computer](/docs/workspace/computer/) em foco. |

### LeapMux Desktop {#leapmux-desktop}

| Ação | macOS | Windows / Linux | Observações |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [Abre a pasta da aba no seu editor](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` ou `⌘Num+` | `Ctrl+=` ou `Ctrl+Num+` | |
| Zoom Out | `⌘-` ou `⌘Num-` | `Ctrl+-` ou `Ctrl+Num-` | |
| Actual Size | `⌘0` ou `⌘Num0` | `Ctrl+0` ou `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` ou `F12` | `Ctrl+Alt+I` ou `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Edição de texto no composer {#text-editing-in-the-composer}

Você não pode mudar estas teclas.

| Onde está o cursor | Tecla | O que faz |
| --- | --- | --- |
| Qualquer texto | `⌘E` / `Ctrl+E` | Ativa ou desativa o formato de código em linha. |
| Texto selecionado ou cursor em um link | `⇧⌘K` / `Ctrl+Shift+K` | Adiciona um link ao texto selecionado ou edita o link atual. |
| A borda do código em linha | `←`, `→` | Move o cursor para dentro ou para fora do código. A posição do cursor mostra de que lado você digita. |
| Qualquer texto | `Shift+Tab` | Ativa ou desativa o modo Plan, quando o agente é compatível com ele. |
| O fim de um formato que você acabou de digitar, como texto em negrito ou um link | `Backspace`, ou `⌘Z` / `Ctrl+Z` | Recupera os caracteres que você digitou. |
| Um popup de preenchimento automático aberto (`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | Percorre as correspondências, aceita o item destacado ou fecha o popup. Quando você aceita uma configuração do agente, como `/model opus`, ela é aplicada imediatamente. |
| Um popup de menções com abas de categorias ou um popup de emojis | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | Muda a categoria das menções ou o tom de pele do emoji. |
| Uma menção selecionada no composer | `Shift+F10` | Mostra as ações disponíveis para a menção. |
| Logo após um emoji (`:laugh:`) ou uma entidade HTML (`&middot;`) substituídos automaticamente | `Backspace` | Restaura o texto literal do código curto ou da entidade em uma única etapa. |
| Um item de lista, uma citação ou um bloco de código | `Tab` | Adiciona um nível de recuo. |
| O início de um item de lista ou de uma citação | `Backspace` | Remove um nível de recuo. |
| Um título | `Tab` | Diminui o título em um nível. |
| O início de um título | `Backspace` | Aumenta o título em um nível. Um título de nível 1 se transforma em um parágrafo normal. |
| Uma tabela | `Tab` | Vai para a próxima célula. Na última célula, adiciona uma linha. |
| Um item de lista vazio | `Enter` | Move o item um nível para fora da lista. No meio de uma lista, isso divide a lista em duas. |
| A primeira ou a última linha de um bloco de código ou de uma tabela | `↑`, `↓` | Move o cursor para o texto acima ou abaixo. Se não houver uma linha para texto ali, adiciona uma, que desaparece se você a deixar vazia. |
| Um bloco de código vazio | `Backspace` | Transforma o bloco em um parágrafo normal. |

Para aceitar uma sugestão de emoji ou de caractere (`:` e `&`), pressione `↑` ou `↓` antes de pressionar `Enter`. Caso contrário, `Enter` mantém a função habitual.

## Mudar um atalho {#change-a-shortcut}

1. Abra **Preferences → Keyboard Shortcuts**.
2. Encontre a linha do comando e clique na tecla dele na coluna **Binding**. O botão mostra **Press Keys…**.
3. Pressione a nova combinação de teclas. Para cancelar, pressione `Esc`.

O LeapMux salva o novo atalho imediatamente, para todos os dispositivos da sua conta. A coluna **Source** muda de “Default” para “Custom”.

{{< screenshot src="preferences-keyboard-shortcuts" alt="Categoria Keyboard Shortcuts de Preferences: uma tabela com as colunas Command, Binding e Source" caption="Na coluna Binding, clique em uma tecla para mudá-la, no × ao lado dela para removê-la ou no + para adicionar outra tecla." >}}

- **Para adicionar uma segunda tecla:** Clique no **+** depois da última tecla e pressione a nova combinação. O comando mantém as outras teclas.
- **Quando um comando tem duas teclas:** Cada tecla tem o próprio botão. A sua nova tecla substitui somente a tecla em que você clicou.
- **Para remover uma tecla:** Clique no **×** ao lado dela. As outras teclas do comando permanecem. Um comando sem tecla mostra “Unbound”. Clique nesse botão para atribuir novamente uma tecla ao comando.
- **Para voltar ao padrão:** Clique em **Reset** na linha. O comando recebe novamente todas as teclas padrão.
- **Quando outro comando tem a combinação:** O LeapMux a recusa e mostra esse comando, mas somente quando os dois comandos têm a mesma [condição](#limit-a-shortcut-to-one-situation). Quando as condições são diferentes, o LeapMux aceita a combinação, e a tecla ainda pode executar o outro comando. Nesse caso, escolha outra combinação.
- **Quando a combinação não tem `⌘`, `Ctrl`, `⌥` / `Alt` nem `⇧`:** Ela não funciona enquanto o cursor está em um campo de texto. As teclas de `F1` a `F12` sempre funcionam ali.

## Usar duas teclas em sequência ou definir uma condição {#use-two-keys-in-sequence-or-set-a-condition}

A tabela em Preferences registra uma combinação para cada tecla. Para atribuir a um comando uma sequência de duas teclas, ou para [limitar um atalho a uma situação](#limit-a-shortcut-to-one-situation), defina a configuração `keybindings` com o [comando `leapmux`](/docs/cli/cli-guide/).

{{< callout type="warning" >}}
`settings set` substitui a lista completa dos seus atalhos personalizados. Primeiro, rode `leapmux settings get keybindings --json` e copie todas as entradas que você quer manter.
{{< /callout >}}

Este exemplo atribui uma sequência a um comando, adiciona uma segunda tecla a outro comando e remove a tecla de um terceiro:

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` é um ID da [tabela abaixo](#command-ids).
- `key` contém a combinação. `$mod` é Command no macOS e Ctrl no Windows e no Linux. Um espaço separa as duas etapas de uma sequência. Pressione as teclas da segunda etapa em até um segundo.
- As entradas de um comando substituem todas as teclas padrão dele. Escreva uma entrada para cada tecla que o comando deve ter, inclusive para uma tecla padrão que você queira manter. Uma única entrada com `key` vazio deixa o comando sem tecla.

Escreva as letras em minúsculas e escreva estas teclas pelo nome: `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp`, `Numpad0` para um dígito do teclado numérico e `grave` para a tecla abaixo de `Esc`. A lista pode conter até 200 entradas. O LeapMux ignora uma entrada para `Escape`.

### Limitar um atalho a uma situação {#limit-a-shortcut-to-one-situation}

Uma entrada pode ter uma condição em `when`, como `"when": "activeTabType == \"terminal\" && !dialogOpen"`. Sem `when`, a entrada usa a condição padrão do comando correspondente. Você pode usar `&&`, `||`, `!`, `==`, `!=` e parênteses.

| Nome | Valor |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"` ou `"usage"` |
| `platform` | `"mac"`, `"windows"` ou `"linux"` |
| `isDesktop` | Verdadeiro no LeapMux Desktop |
| `dialogOpen` | Verdadeiro enquanto uma caixa de diálogo está aberta |
| `sidebarVisible` | Verdadeiro enquanto a barra lateral esquerda está aberta |
| `draftTabActive` | Verdadeiro enquanto a aba atual é um launcher |
| `launcherExpandable` | Verdadeiro enquanto o launcher pode ser ampliado |
| `inputFocused` | Verdadeiro enquanto o cursor está em qualquer campo de texto |
| `editorFocused` | Verdadeiro enquanto o cursor está em um editor de Markdown |
| `chatInputFocused` | Verdadeiro enquanto o cursor está no composer |
| `chatInputEmpty` | Verdadeiro enquanto o composer está vazio |
| `terminalFocused` | Verdadeiro enquanto um terminal está em foco |
| `browserFocused` | Verdadeiro enquanto a página de uma aba de navegador está em foco |
| `browserPaneFocused` | Verdadeiro enquanto qualquer parte de uma aba de navegador está em foco, como a barra de ferramentas dela |
| `computerPaneFocused` | Verdadeiro enquanto qualquer parte de uma aba de Computer está em foco, como a barra de ferramentas dela |

### IDs dos comandos {#command-ids}

| Grupo | IDs |
| --- | --- |
| Aplicativo e workspaces | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| Abas | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, de `app.switchToTab1` a `app.switchToTab9`, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| Navegação | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| Launcher | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| Layout e visualização | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| Arquivos | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| Chat | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| Terminal | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| Abas de navegador | `browser.selectElement` |
| Abas de Computer | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## Se um atalho não faz nada ou é executado por acidente {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **Um navegador da web usou a tecla.** Consulte [Teclas que um navegador da web reserva para si](#keys-that-a-web-browser-keeps-for-itself).
- **Você pressionou `AltGr`.** `AltGr` digita um caractere, como `€`; por isso, o LeapMux não executa nenhum atalho com essa tecla. Para um atalho com `Ctrl+Alt`, pressione `Ctrl` e a tecla `Alt` esquerda.
- **Um método de entrada está ativo.** O LeapMux não executa nenhum atalho enquanto você compõe texto em chinês, japonês, coreano ou outro idioma. O `Enter` que confirma o texto não envia a mensagem.

Os atalhos com uma letra ou um dígito usam a posição da tecla; por isso, eles ficam no mesmo lugar em todos os layouts de teclado. O LeapMux mostra a letra que um teclado dos Estados Unidos tem nessa posição. Em um teclado francês, por exemplo, a tecla `A` aparece como `Q`.

## Páginas relacionadas {#related}

- A página [Preferências](/docs/preferences/settings/) lista todas as outras configurações.
- A página [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/) explica o que acontece com uma mensagem enquanto o agente trabalha.
- A página [Terminais](/docs/workspace/terminals/) explica o terminal Quake.
