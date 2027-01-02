---
title: "Abrir uma aba"
description: "Abra um agente, um terminal ou uma página da web em uma nova aba: use o launcher, escolha a pasta, coloque uma aba abaixo da aba pai e recupere um rascunho."
type: docs
weight: 2
source_blob: fcc2025d52131ba8e489304317a1402f22fd2257
---

Um novo agente, um novo terminal ou uma nova página da web abre em uma aba própria. Esta página mostra como abrir uma aba, em qual pasta ela é iniciada e como manter uma aba auxiliar abaixo da aba pai.

Para fechar, reabrir ou mover uma aba aberta, consulte [Abas](/docs/workspace/tabs/).

## Usar o launcher {#use-the-launcher}

1. Na barra de abas de um tile, clique em **New Agent**, **New Terminal**, **New Browser** ou **New Computer**. O **launcher** é aberto no tile. O launcher é o formulário que inicia uma aba.
2. Preencha o formulário.
3. Clique no botão do formulário, por exemplo, **Open Terminal**. A nova aba substitui o formulário.

Na ordem manual, uma nova aba fica logo depois da aba a partir da qual você a abriu quando as duas não estão fixadas e pertencem à mesma lista. Caso contrário, a nova aba vai para o final da lista dela. Uma [ordenação automática](/docs/workspace/workspaces/#arrange-the-rows) pode colocá-la em outro lugar.

Em um tile estreito ou no celular, um único botão **+** substitui os quatro botões. Clique nele e escolha **Agent**, **Terminal**, **Browser** ou **Computer** no launcher.

{{< screenshot src="tab-bar-more-menu" alt="Tile estreito com um único botão + e um menu aberto que lista agentes, terminais com três shells, Browser, Side Chats, Reopen Closed Tab e duas opções em Advanced" caption="Um tile estreito mostra o botão + e o menu da seta aberto." >}}

A seta ao lado dos botões abre um menu. Escolha nele um agente ou um shell para iniciá-lo imediatamente, na pasta da aba atual.

O atalho para um agente é `⌘N` / `Ctrl+N`, e para um terminal, `⌘T` / `Ctrl+T`. Em um navegador web, use os botões, porque a maioria dos navegadores [reserva essas teclas para si](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

Para abrir uma aba igual a uma que você já tem, clique com o botão direito na aba existente e escolha **New Tab with Same Settings**:

- Para um agente, o LeapMux inicia uma nova conversa com o mesmo agente, a mesma pasta, o mesmo modelo, o mesmo nível de esforço e as mesmas permissões. Para manter também a conversa, use [**Fork Agent…**](/docs/agents/restart-and-fork/).
- Para um terminal, o LeapMux inicia o mesmo shell na mesma pasta. Ele não roda novamente o primeiro comando.

### A pasta de uma nova aba {#the-folder-of-a-new-tab}

O local em que você abre uma aba determina a máquina e a pasta dela:

| Onde você abre a aba | Onde ela é iniciada |
| --- | --- |
| Na barra de abas ou com um atalho, como `⌘N` / `Ctrl+N` | Na pasta da aba atual desse tile |
| No menu de uma aba | Na pasta dessa aba |
| No menu de um checkout na barra lateral esquerda | Na pasta raiz do checkout |
| No menu de uma pasta | Nessa pasta |
| Em um tile vazio ou em uma aba sem pasta, como **Usage** | Na última pasta que você escolheu no launcher nessa máquina |

Um terminal aberto pelo menu de uma pasta inicia o shell nessa pasta, mas a própria aba mantém a pasta da aba a partir da qual você abriu o terminal. Por isso, um agente aberto com **New Agent** nesse terminal é iniciado na pasta da aba, e não na pasta do shell.

O launcher mostra a pasta, para que você possa escolher outra antes de iniciar. Quando a aba atual está em uma worktree, a nova aba é iniciada na mesma worktree com **Use Current State**.

Quando a pasta da aba atual não existe mais, o launcher mostra a última pasta que você escolheu nessa máquina. Quando a máquina está offline, o launcher seleciona uma máquina que está online e mostra a última pasta que você escolheu nela. Se você ainda não tiver escolhido uma pasta, ele mostra a sua pasta pessoal.

O LeapMux memoriza uma pasta somente quando você a escolhe no launcher. Uma aba iniciada na pasta de outra aba não muda a pasta memorizada.

## Abrir uma aba filha {#open-a-child-tab}

Uma aba filha é uma aba que a barra lateral mostra abaixo da aba pai. Use-a como apoio a uma tarefa mais longa — por exemplo, para um revisor ou uma execução de testes. Uma aba filha pode usar uma máquina, um repositório ou um branch diferente dos da aba pai.

1. Clique com o botão direito na aba de um agente ou de um terminal. Em uma tela sensível ao toque, mantenha a aba pressionada.
2. Escolha **New Child Tab…**.
3. No launcher, escolha **Agent**, **Terminal** ou **File** e abra a aba.

Para mudar o grupo de uma aba aberta, use o mesmo menu:

- **Make Child Tab…** coloca a aba abaixo de uma aba pai. Você também pode arrastar a linha da barra lateral sobre o meio de um agente ou de um terminal. Use as bordas para [mudar a ordem](/docs/workspace/tabs/#move-a-tab).
- **Change Tab Parent…** seleciona outra aba pai.
- **Move to Top Level** desvincula a aba da aba pai.

Somente um agente ou um terminal pode ser uma aba pai. Uma aba filha que você abre no aplicativo usa o modo de notificação **Normal**. Uma aba filha que um agente ou um script abre com `--child` ou `--parent` começa no modo **Delegated to Parent**, portanto a aba pai cuida dos alertas dela até que você assuma o controle ou a aba pai pare (consulte [Abas](/docs/workspace/tabs/#tab-notifications)). Uma aba filha delegada volta para **Normal** quando você a move para o nível superior ou para outro workspace sem a aba pai.

Quando você fecha uma aba pai, o LeapMux também fecha todas as abas filhas dela. Antes disso, a caixa de diálogo **Close Tabs** mostra quais são elas e o trabalho que será interrompido. Para manter uma aba filha aberta, mova-a para o nível superior antes de fechar a aba pai.

## Rascunhos {#drafts}

Um rascunho é uma aba que você ainda não iniciou. Quando você digita no launcher e vai para outra aba, o LeapMux mantém o rascunho na barra de abas. Um ponto marca um rascunho com alterações.

- Os rascunhos permanecem neste navegador por até 30 dias, mesmo depois de você recarregar a página. Outros dispositivos não os mostram.
- Um arquivo que você anexou a um rascunho não é mantido depois que você recarrega a página.
- Se você digitar algo para um agente e depois abrir um terminal, o LeapMux mantém o texto não usado como um rascunho fechado. Clique em **Restore** na mensagem ou use [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab).
- `Esc` fecha o rascunho. **Undo** e **Reopen Closed Tab** trazem de volta um rascunho com alterações.

Se você fechar um tile com rascunhos que editou, o LeapMux pergunta o que fazer com eles. Para mantê-los, escolha **Move Drafts to Surviving Tile**.

Você pode continuar digitando enquanto o Hub verifica uma alteração de layout. Somente uma inicialização que precisa do novo tile aguarda confirmação. Você pode abrir uma aba em outro tile que não foi alterado.

Se o Hub recusar a alteração, o rascunho volta para o tile original com as suas edições. Se o LeapMux não conseguir confirmar onde abrir a aba, verifique o tile antes de clicar em **Use This Tile** e iniciar a aba.

## Se o LeapMux não confirmou a abertura de uma aba {#if-leapmux-did-not-confirm-that-a-tab-opened}

A conexão pode falhar enquanto uma aba é aberta. Nesse caso, o agente ou o shell pode estar em execução mesmo que você não veja nenhuma aba, portanto não o inicie uma segunda vez. Abra o launcher, encontre **Pending launches** e clique em **Retry Same Launch**. O LeapMux solicita o resultado da primeira inicialização e não envia novamente a sua mensagem nem o seu comando.

## Páginas relacionadas {#related}

- [Iniciar um agente](/docs/agents/start-an-agent/): os campos do launcher para um agente.
- [Abas](/docs/workspace/tabs/): alterne entre abas e feche-as, reabra-as ou mova-as.
- [Comandos de workspaces e abas](/docs/reference/commands/workspaces-and-tabs/): abra uma aba a partir de um script.
