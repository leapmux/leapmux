---
title: "Arquivos e diffs"
description: "Veja o que um agente alterou, compare versões de um arquivo, envie linhas ao agente com um comentário e pré-visualize Markdown, imagens e HTML."
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

A seção **Files** da barra lateral direita mostra a pasta da aba ativa, na máquina em que essa aba roda. Use-a para ver o que um agente alterou, ler um arquivo e enviar linhas de volta ao agente com um comentário.

Não é possível editar um arquivo aqui. Peça a alteração a um agente ou use um editor em uma [aba de terminal](/docs/workspace/terminals/).

## Ver o que um agente alterou {#see-what-an-agent-changed}

1. Selecione a aba do agente. A seção **Files** passa a mostrar a pasta desse agente.
2. Escolha **Changes** na parte superior da seção. A lista mostra cada arquivo que difere do último commit e cada arquivo novo.
3. Clique em um arquivo. Ele é aberto em uma aba como um diff entre o último commit (`HEAD`) e o arquivo no disco.
4. Para ver as duas versões lado a lado, clique em **Split**; para vê-las em uma única coluna, clique em **Unified**. **Preferences → Appearance → Diff view** define o layout dos próximos diffs que você abrir.

{{< screenshot src="file-browser-diff" alt="Seção Files com o filtro Changes, que lista três arquivos alterados com o número de linhas adicionadas e excluídas. Um diff de backoff.go está aberto ao lado dela." caption="O filtro Changes lista os arquivos que diferem do último commit. Um clique abre o diff." >}}

O diff acompanha o arquivo: quando o agente altera o arquivo novamente, a aba aberta mostra a nova versão.

Para revisar uma alteração do início ao fim, incluindo o commit, consulte [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/).

### Alterações preparadas (staged) e não preparadas (unstaged) {#staged-and-unstaged-changes}

O filtro que você escolhe na parte superior da seção define o que um clique abre. **Branch** e **Changes** mostram a contagem de arquivos em tempo real:

| Filtro | Arquivos na lista | Um clique abre |
| --- | --- | --- |
| **All** | Todos os arquivos | O arquivo como está no disco |
| **Branch** | Arquivos que diferem do branch base: commits, alterações sem commit e arquivos novos | A versão da qual o branch partiu, comparada com o arquivo no disco |
| **Changes** | Arquivos com alterações sem commit e arquivos novos | `HEAD` comparado com o arquivo no disco |

Quando o repositório tem alterações preparadas, **Changes** exibe os botões **All**, **Staged** e **Unstaged** abaixo da barra de filtros. **Staged** mostra somente arquivos preparados e abre `HEAD` comparado com a cópia preparada; **Unstaged** mostra somente arquivos não preparados e abre `HEAD` comparado com o arquivo no disco.

Na aba, **Base** mostra a versão da qual o branch partiu, **HEAD** mostra a versão do último commit, e **Working** mostra o arquivo no disco.

Quando um arquivo tem alterações preparadas e não preparadas, mais dois botões aparecem. **vs Working** compara `HEAD` com o arquivo no disco. **vs Staged** compara `HEAD` com a cópia preparada, que é o que o próximo commit contém.

{{< screenshot src="file-browser-split-diff" alt="Diff na visualização Split. A barra de ferramentas acima dele mostra Base, HEAD, Working, Unified, Split, vs Working, vs Staged e Mark Viewed." caption="Os botões acima de um arquivo definem a versão, o layout e a comparação." >}}

### Tudo o que um branch altera {#everything-that-a-branch-changes}

Escolha **Branch** quando um agente faz commit do próprio trabalho. O texto acima da lista mostra o número de arquivos e o branch base, como **4 changed since main**. Clique nele para [escolher outro branch base](/docs/guides/review-a-change/#choose-the-base-branch).

- **Mark Viewed**, acima de um diff, marca um arquivo que você leu. A marcação vale para o conteúdo que o arquivo tem nesse momento. Depois da próxima alteração, a aba do arquivo mostra **Changed since last review**, e **Since Last Review** mostra somente essa alteração.
- Tanto **Branch** quanto **Changes** começam em **Tree View** e compartilham o alternador **Tree View** / **Flat List**. Em **Branch**, **Sort By → Review Risk** ordena os arquivos para a revisão: primeiro, os esquemas de banco de dados e as definições de API; depois, os arquivos de build e os arquivos de lock; por fim, o código-fonte, os testes e os documentos.
- **Comment**, na barra de ferramentas de uma seleção, cria um rascunho de comentário em Markdown com anexos opcionais em diffs (incluindo linhas removidas e adicionadas juntas), arquivos de código-fonte, Markdown renderizado, pré-visualizações de HTML, artefatos, mensagens do chat ou saída de terminais. Comentários em código e diffs aparecem embutidos abaixo das linhas comentadas; comentários em texto renderizado, artefatos e mensagens do chat aparecem destacados com um marcador. Um comentário sobre a saída de um terminal aparece somente em **Drafts**. Abra **Drafts** na barra de título ou abaixo de um arquivo para filtrar, ir direto ao local, editar ou enviar os seus rascunhos ao agente escolhido. Um comentário sobre linhas aparece em cada visualização que inclui a versão dessas linhas. Por exemplo, um comentário sobre uma linha adicionada de um diff com o arquivo no disco também aparece em **Working**. O editor de um comentário que você não salvou segue a mesma regra e mantém o texto. Quando as linhas de um comentário não contêm mais o texto que você comentou, por exemplo, depois que o agente edita o arquivo, o comentário permanece na mesma linha e mostra **Anchor moved** e o texto que você comentou. Enquanto o arquivo está aberto, **Drafts** mostra o mesmo selo. Quando uma visualização não pode mostrar um comentário, a barra abaixo do arquivo informa o motivo: **1 comment in another version**, **1 comment on a line not shown here** ou **1 comment past the shown part**. Um comentário não salvo aparece ali como **1 unsaved comment**. Clique em **Show** nessa barra para ir até o comentário.

As suas marcações de arquivo visualizado pertencem ao branch, e os seus rascunhos de comentários ficam no escopo do workspace em todas as abas — incluindo pastas fora do Git e checkouts sem branch (detached HEAD). Você os vê em todos os dispositivos, e `leapmux git review` usa os mesmos comentários de branch e marcações. Uma alteração feita em outro dispositivo ou na linha de comando aparece imediatamente. Marcar um arquivo como visualizado ainda exige um branch ativo, portanto **Mark Viewed** fica desativado em detached HEAD.

{{< screenshot src="branch-review-comments" alt="Seção Files com o filtro Branch mostrando 3 changed since main e 1 of 3 viewed, ao lado de um diff de backoff.go com Mark Viewed, um rascunho de comentário de revisão nas linhas 18-19 e o botão Send 2 Comments." caption="Branch lista todos os arquivos alterados no branch, acompanha as marcações Viewed e reúne rascunhos de comentários de revisão para enviar todos de uma vez." >}}

## Enviar linhas a um agente {#send-lines-to-an-agent}

1. Arraste sobre os números de linha de um arquivo ou de um diff para selecionar linhas inteiras. Você também pode selecionar uma parte do texto.
2. Clique em **Quote** na pequena barra de ferramentas que aparece. Antes, passe o ponteiro sobre o botão para ver qual agente recebe as linhas.
3. O composer, a caixa de mensagem abaixo do chat, agora contém o caminho, os números de linha e as linhas. Escreva seu comentário abaixo delas e envie a mensagem.

O LeapMux escolhe um agente que está na sua tela e trabalha no mesmo checkout, ou seja, na mesma cópia do repositório. Se não houver nenhum, ele escolhe o último agente que você usou.

**Paste into Chat**, na mesma barra de ferramentas, insere o mesmo texto sem as marcas de citação. **Copy** o coloca na sua área de transferência.

Para perguntar sobre as linhas sem enviar uma mensagem ao agente, clique em **Ask in Side Chat…**. O [chat paralelo](/docs/agents/side-chats/) é aberto abaixo das linhas.

{{< screenshot src="side-chat-inline" alt="Diff de um arquivo Go com um chat paralelo abaixo de duas linhas adicionadas. Ele mostra duas perguntas com as respostas e o campo para uma pergunta de acompanhamento." >}}

Para fazer referência a um arquivo inteiro, abra o menu **`⋯`** dele e escolha **Mention in Chat**. Isso adiciona o caminho à sua mensagem, como `@src/app.ts`.

## Encontrar um arquivo {#find-a-file}

Digite no campo de busca acima da lista de arquivos para filtrar por nome de arquivo ou caminho em **All**, **Branch** ou **Changes**. Buscar em **All** também encontra arquivos correspondentes dentro de pastas fechadas; pressione `Escape` para limpar o filtro.

O LeapMux lê a pasta novamente cada vez que um agente conclui um turno. Para lê-la em outro momento, clique em **Refresh** (`⌘R` / `Ctrl+R`).

Os ícones no cabeçalho da seção têm as outras funções:

- **Locate Active File** mostra o arquivo da aba ativa na árvore.
- **Collapse All** fecha todas as pastas.
- **Hide Hidden Files** e **Show Hidden Files** (`⇧⌘H` / `Ctrl+Shift+H`) ocultam e mostram arquivos como `.env`. O LeapMux os mostra por padrão.
- **Sort By** ordena os arquivos por nome, data de alteração, tamanho, tipo ou (em **Branch**) **Review Risk**.
- **Tree View** e **Flat List** alternam a visualização de **Branch** e **Changes** e mantêm a sua escolha nas duas abas.

Um agente pode ter [mais de uma pasta](/docs/agents/start-an-agent/). Nesse caso, um menu acima da árvore define a pasta que **Files** mostra.

A cor de um ícone mostra o estado de um arquivo. Verde indica um arquivo novo ou preparado, âmbar indica um arquivo alterado, e vermelho indica um conflito de merge. Os números ao lado de um nome contam as alterações: `+16 -9 *1` significa 16 linhas adicionadas, 9 linhas excluídas e 1 arquivo novo.

Uma pasta com mais de 256 entradas mostra as 256 primeiras por nome.

### Ações em um arquivo ou em uma pasta {#actions-on-a-file-or-a-folder}

O menu **`⋯`** de uma linha tem estas ações:

- **Mention in Chat** adiciona o caminho à sua mensagem para um agente.
- **Open as Child Tab…** abre o arquivo abaixo de outra aba na barra lateral.
- **Open a Terminal Tab Here** inicia um shell na pasta.
- **Copy Path** e **Copy Relative Path** copiam o caminho.
- **Download** salva o arquivo no seu dispositivo. O LeapMux Desktop tem **Save As…** e **Save to Downloads** em vez dessa ação.

{{< screenshot src="file-context-menu" alt="Menu de um arquivo na seção Files, com o tamanho e a data de alteração, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path e Download." caption="O menu de um arquivo também mostra o tamanho e a hora da última alteração dele." >}}

## Ler um arquivo {#read-a-file}

| Tipo | O que você vê | Limite |
| --- | --- | --- |
| Texto e código | O texto com números de linha e cores | 1 MiB inicial e no máximo 16.384 linhas |
| Markdown | **Rendered View**, **Side-by-Side View** ou **Source View** | 1 MiB inicial |
| Imagem | A imagem, que você pode ampliar e mover | 5,25 MiB |
| SVG | A imagem, o código-fonte ou ambos | 5,25 MiB |
| HTML | **Preview** ou **Source** | 10 MiB para a pré-visualização |
| Qualquer outro arquivo | Um botão de download e **Show Anyway** para ver os bytes | |

O LeapMux corta uma linha depois de 1.000 caracteres. Um botão no ponto do corte mostra o restante da linha.

{{< screenshot src="file-viewer-markdown" alt="Arquivo README na visualização lado a lado, com o texto renderizado à esquerda e o código-fonte Markdown à direita. Três ícones no canto superior direito alternam a visualização." caption="Três ícones alternam um arquivo Markdown ou SVG entre a visualização renderizada, as duas visualizações e o código-fonte." >}}

Em **Rendered View** e **Side-by-Side View**, um arquivo Markdown longo com dois ou mais títulos exibe um painel flutuante **Contents** no canto superior direito. Ele destaca a seção atual conforme você rola, e um clique leva diretamente a esse título. Em uma área larga, o painel abre expandido; **Minimize Table of Contents** o recolhe para um botão de ícone **Show Table of Contents** e memoriza sua escolha para outros arquivos. Em uma área estreita, ele abre minimizado.

Para ampliar uma imagem, mantenha `⌘` ou `Ctrl` pressionado e gire a roda do mouse, ou faça o gesto de pinça. Arraste para mover a imagem.

### Arquivos HTML {#html-files}

Um arquivo HTML é aberto como uma página sem scripts. Para rodar um script simples em uma pré-visualização isolada, clique em **Run Preview**. Quando o arquivo muda, o LeapMux encerra o script e mostra a nova versão.

A pré-visualização é compatível somente com uma parte do HTML e do CSS. Para ver a página completa, clique no ícone de globo, **Open in Offline Browser Tab**. Assim, a página roda em um navegador real, sem conexão de rede. Ela é uma cópia desse momento e não acompanha alterações posteriores. Para uma página que precisa de um servidor, abra o seu servidor de desenvolvimento em uma [aba de navegador](/docs/workspace/browser/).

## Guardar uma versão de um arquivo {#keep-a-version-of-a-file}

**Save as Artifact**, na parte superior de um arquivo, salva o conteúdo como um [artefato](/docs/workspace/artifacts/). Um artefato mantém todas as versões que você salva, mesmo depois que o arquivo muda ou desaparece. Em um diff, clique primeiro em **Working** ou **HEAD**, porque o LeapMux salva uma versão do arquivo, e não o diff.

## Se algo der errado {#if-something-goes-wrong}

- **Os filtros não aparecem:** A pasta não está em um repositório Git. Se você escolheu a pasta em um launcher e ainda não abriu a aba, clique primeiro em **Refresh**.
- **Você não vê as suas últimas alterações:** Clique em **Refresh**.
- **Você quer ler a cópia preparada como um arquivo:** Nenhum botão a mostra. Rode `leapmux file open <path> --view-mode staged` em uma aba de terminal.
- **Um arquivo desapareceu enquanto a aba dele estava aberta:** Deixe a aba aberta. Ela mostra o arquivo novamente quando ele volta a existir.
- **Você precisa de um arquivo da pasta Scratch de um agente que você fechou:** Clique em **New Agent**, abra o menu de pastas e escolha **Previous Scratch Folders**. Escolha a pasta e abra o agente. Com isso, **Files** mostra a pasta.

## Páginas relacionadas {#related}

- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): do diff ao commit.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): onde ficam as alterações de cada agente e como fazer push delas.
- [Artefatos](/docs/workspace/artifacts/): salve, compare e cite resultados.
