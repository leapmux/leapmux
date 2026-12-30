---
title: "Tiles e janelas flutuantes"
description: "Coloque um agente, o diff dele e um terminal lado a lado: divida um tile, crie uma grade, deixe uma aba flutuar acima das outras e oculte as barras laterais."
type: docs
weight: 5
source_blob: b3ec1d1c847e1f8af8ef275596b2049a1ac17476
---

Um tile é uma área da janela com a própria barra de abas e mostra uma aba por vez. Esta página mostra como dividir a janela em vários tiles e como deixar uma aba flutuar acima deles, para que você veja várias abas ao mesmo tempo.

O LeapMux mantém o layout de cada workspace. Ele mostra o mesmo layout em [todos os seus dispositivos](/docs/workspace/workspaces/#use-a-workspace-on-several-devices), exceto no celular, que mostra um tile por vez.

{{< screenshot src="tabs-tiling-layout" alt="Workspace com três tiles: um agente de programação à esquerda, um diff de arquivo no canto superior direito e um terminal no canto inferior direito" caption="Um agente, o diff da alteração dele e um terminal ocupam três tiles." >}}

## Colocar duas abas lado a lado {#put-two-tabs-side-by-side}

1. Clique em **Split Vertically** na extremidade direita da barra de abas. Um novo tile é aberto à direita, com o texto “No tabs in this tile.” (não há abas neste tile).
2. Clique com o botão direito em uma aba e escolha **Move to Tile**. Selecione o tile vazio. Se preferir abrir uma nova aba nele, clique no tile. O tile passa a mostrar o launcher, que é o formulário que abre uma aba.

O nome de uma divisão descreve a linha divisória:

| Botão | Resultado | Atalho |
| --- | --- | --- |
| **Split Vertically** | Dois tiles lado a lado | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Dois tiles, um acima do outro | `⌘\` / `Ctrl+\` |

As abas do tile antigo permanecem no tile da esquerda ou no de cima. Você pode dividir um tile novamente, em até três níveis de profundidade. Depois disso, o tile não tem mais botões de divisão. Uma janela flutuante não tem esse limite.

{{< video-clip src="tiling-floating-layout" alt="Demonstração animada que divide um tile lado a lado e depois em cima e embaixo, escolhe Move to Tile para duas abas de arquivo, leva a aba do agente para uma janela flutuante, move a janela para o canto inferior direito e a torna translúcida, encaixa a aba novamente com Move to Tile e roda os testes no terminal Quake" caption="Divida os tiles, mova abas para eles e deixe o agente flutuar acima deles." >}}

Um tile com menos de 172 pixels de largura tem um único botão **`…`** no lugar dos outros. O menu desse botão abre uma nova aba, divide ou fecha o tile e contém **Make a 2×2 Grid**. Ele não tem um comando para levar uma aba para uma janela flutuante. Para isso, pressione `⇧⌘O` / `Ctrl+Shift+O`.

## Mudar o tamanho de um tile {#change-the-size-of-a-tile}

Arraste a linha entre dois tiles. Um tile mantém pelo menos 5% do espaço que compartilha com os vizinhos.

## Criar uma grade {#make-a-grid}

Uma grade divide um tile em linhas e colunas em uma única etapa.

1. Clique em **Make Grid** na extremidade direita da barra de abas.
2. Clique na célula que corresponde ao tamanho, por exemplo, 2 × 2. Para uma grade maior, digite o número de linhas e de colunas, até 20 de cada, e clique em **Create**.

{{< screenshot src="tile-grid-popover" alt="Seletor de grade de 6 por 9 células com 3 por 4 células selecionadas e duas caixas para linhas e colunas com um botão Create" caption="Selecione o tamanho com o mouse ou digite as linhas e as colunas." >}}

As abas do tile antigo são movidas para a célula superior esquerda. As outras células ficam vazias.

## Fechar um tile {#close-a-tile}

1. Clique em **Close Tile** na extremidade direita da barra de abas. Uma grade tem um único botão **Close Grid**, na célula superior direita. Ele fecha a grade inteira.
2. Se o tile tiver abas, a caixa de diálogo **Close Tabs** é aberta. Escolha o que acontece com elas:
   - **Move Tabs** mantém as abas. Elas são movidas para o tile ao lado ou para o único tile que substitui a grade.
   - **Close N Tabs** fecha as abas. Isso encerra os agentes e os shells delas.

Não é possível fechar o último tile de um workspace.

## Deixar uma aba flutuar acima dos tiles {#float-a-tab-above-the-tiles}

Uma janela flutuante mostra uma aba acima dos tiles, dentro da janela do LeapMux.

{{< screenshot src="floating-window" alt="Workspace com três tiles e uma janela flutuante de terminal transparente acima do canto inferior direito" caption="Um terminal flutua acima dos tiles. Você pode ler o texto atrás dele." >}}

1. Selecione a aba.
2. Clique em **Pop Out to Floating Window** na extremidade direita da barra de abas ou pressione `⇧⌘O` / `Ctrl+Shift+O`.

Para colocar a aba de volta, clique em **Pop In to Main Window** ou pressione as mesmas teclas novamente enquanto a janela flutuante está em foco.

| Para | Faça isto |
| --- | --- |
| Mover a janela | Arraste a barra de título dela. A janela se encaixa em uma borda próxima. |
| Mudar o tamanho dela | Arraste uma borda ou um canto |
| Torná-la transparente | Gire a roda do mouse sobre a barra de título dela, até o mínimo de 20% de opacidade |
| Mostrar várias abas nela | Escolha **Move to Tile** no menu de cada aba e selecione a janela, ou divida a janela |
| Fechá-la | Clique em **×** na barra de título dela. Se ela tiver abas, você escolhe entre **Move Tabs** e **Close N Tabs**. |

Quando você move a última aba para fora de uma janela com um único tile, o LeapMux fecha a janela se ela permanecer vazia e não tiver nenhum rascunho. Se outra aba chegar durante a movimentação, a janela permanece aberta.

## Usar o launcher em um tile pequeno {#use-the-launcher-in-a-small-tile}

Um tile vazio mostra o launcher quando você clica nele. Um tile pequeno não tem espaço para o formulário, portanto mostra somente os botões **Agent**, **Terminal** e **Browser**. Um tile muito pequeno, ou um tile cujo formulário você já começou a preencher, mostra um único botão: **New Tab** ou **Resume Draft**. Clique em um botão, e o LeapMux abre o formulário sobre todos os tiles. Para voltar ao tile, pressione `Esc` ou clique em **Exit Full View**.

Para usar o formulário grande em qualquer tile, pressione `⇧⌘F` / `Ctrl+Shift+F`.

## Mostrar ou ocultar as barras laterais {#show-or-hide-the-sidebars}

A barra lateral esquerda contém seus workspaces e seus Workers. A barra lateral direita contém os arquivos, os artefatos e as tarefas em segundo plano da aba atual.

- **Ocultar ou mostrar:** Pressione `⇧⌘[` / `Ctrl+Shift+[` para a barra lateral esquerda e `⇧⌘]` / `Ctrl+Shift+]` para a direita. Os dois botões de barra lateral na barra de título fazem o mesmo.
- **Mudar a largura:** Arraste a borda da barra lateral.

O LeapMux também oculta as barras laterais quando elas precisam de mais da metade da janela. Elas reaparecem quando a janela tem largura suficiente.

## Layout no celular {#layout-on-a-phone}

Uma janela com menos de 768 pixels de largura mostra um tile por vez. Ela não tem divisões, grades nem janelas flutuantes. O layout do workspace não muda, portanto uma janela maior continua mostrando todos os tiles.

Deslize para a direita para abrir a barra lateral esquerda, e deslize para a esquerda para abrir a barra lateral direita. Consulte [Usar um celular ou outro computador](/docs/machines/phone-and-other-devices/).

{{< video-clip src="phone-agent" alt="Demonstração animada do LeapMux no navegador de um celular: um agente pergunta qual estratégia de jitter usar, o usuário responde com dois toques, e o agente edita o código, compila o módulo e termina a resposta com um diagrama do backoff" caption="Responda a um agente com dois toques no celular." >}}

## Páginas relacionadas {#related}

- [Abas](/docs/workspace/tabs/): mova, feche e reabra uma aba.
- [Terminais](/docs/workspace/terminals/#quake-terminal): mostre um shell sobre os seus tiles com uma única tecla.
- [Comandos de layout](/docs/reference/commands/layout-and-windows/): divida tiles e mova janelas a partir de um script.
