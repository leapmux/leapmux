---
title: "Grupos de artefatos"
description: "Guarde capturas de tela, relatórios e tabelas relacionados de um agente em um só grupo. Navegue pela galeria, baixe-o como arquivo ZIP e publique uma pasta."
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

Um **grupo de artefatos** é uma pasta de [artefatos](/docs/workspace/artifacts/) relacionados, como as capturas de tela e o relatório de uma execução de testes. Ele pode conter subgrupos, e cada artefato nele mantém as próprias versões.

## Obter um grupo de um agente {#get-a-group-from-an-agent}

1. Peça vários resultados relacionados, por exemplo:

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. Um único cartão para o grupo inteiro aparece no chat, com miniaturas das primeiras imagens dele. Clique em uma miniatura para abrir uma pré-visualização da imagem sobre o chat. Para pré-visualizar outro arquivo, clique em **View Contents** e depois no nome do arquivo. Para ver a galeria, clique em **Open in Tab** no cartão.

Na pré-visualização, clique em **Previous Item** ou **Next Item**, ou pressione `[` ou `]`. Assim, você pode percorrer todos os artefatos do grupo, inclusive os dos subgrupos. Pressione `Esc` para voltar ao chat.

Quando o agente altera um arquivo e publica a pasta novamente, o arquivo recebe uma nova versão e o grupo continua o mesmo. Uma aba aberta mostra a alteração sem precisar recarregar.

## Navegar por um grupo {#look-through-a-group}

A aba de um grupo abre na galeria dele. Uma lista à esquerda mostra os subgrupos e os artefatos do grupo. Em um tile estreito, a lista aparece acima da galeria. No celular, um menu na parte superior substitui a lista.

- **Escolher o que ver:** **This Folder** mostra os subgrupos e os artefatos de uma pasta. **All Items** mostra juntos os artefatos de todos os subgrupos. Os botões abaixo do título mostram apenas um tipo, como as imagens. **List** mostra linhas em vez de miniaturas.
- **Abrir um artefato:** Clique no cartão dele. Com isso, a aba mostra o artefato com as versões dele, da mesma forma que uma [aba própria](/docs/workspace/artifacts/#read-and-compare). **Open in Tab** abre uma aba assim.
- **Ir para o próximo:** Clique em **Previous Item** ou **Next Item**, ou pressione `[` ou `]`. Você percorre os artefatos que a galeria mostrou; portanto, filtre primeiro a galeria por imagens para ver apenas elas. `Esc` volta para a galeria.
- **Abrir um subgrupo:** Clique nele na galeria ou na lista. **Open Group in Tab** o abre em uma aba própria.

O caminho acima de um artefato ou subgrupo começa com **Gallery**. Para voltar ao nível mais alto do grupo, clique nesse botão. Se não houver espaço no caminho para os nomes das pastas, abra **Parent Folders** (⋯) e escolha uma pasta.

## Guardar um grupo, criar um link para ele e ocultá-lo {#keep-link-and-hide-a-group}

- **Guardar uma cópia:** Clique em **Download Archive** na galeria. O arquivo ZIP contém a versão mais recente de cada artefato, nas pastas do grupo.
- **Criar um link para o grupo:** Clique em **Copy Group Link**. O link abre somente na sua própria conta.
- **Encontrar novamente:** A seção **Artifacts** e a **Artifacts Library** mostram um grupo em uma única linha. Na biblioteca, clique na seta da linha para ver o conteúdo. A pesquisa também encontra um arquivo dentro de um grupo.
- **Ocultar:** Selecione a linha na biblioteca e clique em **Hide**. Isso oculta tudo o que está no grupo. Os links no chat continuam funcionando.

## Publicar uma pasta com um comando {#publish-a-folder-from-a-command}

Um agente usa estes comandos durante o próprio turno, e você pode usá-los em uma aba de terminal.

1. Publique uma pasta. Substitua `<folder>` pelo caminho dela. Cada pasta dentro dela se torna um subgrupo.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   A resposta contém o `groupId`.

2. Depois de alterar alguns arquivos, publique a mesma pasta novamente. Substitua `<group>` pelo `groupId`.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   Cada arquivo alterado recebe uma nova versão. Um arquivo novo se torna um novo artefato no grupo.

3. Verifique o resultado:

   ```sh
   leapmux artifact group get <group> --json
   ```

Estas opções ajudam em um script:

- **Deixar arquivos de fora:** Passe `--exclude "*.log"`. O LeapMux sempre deixa `.git` de fora.
- **Reunir artefatos publicados um a um:** Passe `--artifact <artifact>` para cada artefato, com ou sem uma pasta. Cada artefato vai para o grupo com todas as versões. O artefato mantém o nome do arquivo ou usa o título quando não tem nome de arquivo. Quando o grupo já contém esse nome, o LeapMux acrescenta um número, como em `screenshot-2.png`.
- **Arquivos removidos:** Um artefato permanece no grupo quando o arquivo dele não está mais na pasta. Passe `--prune` para removê-lo do grupo.
- **Um único arquivo:** `leapmux artifact publish <file> --group <group>` adiciona um artefato ao grupo.
- **Sem cartão no chat:** Passe `--no-card`.
- **Arquivo ZIP:** `leapmux artifact group get <group> --output <file>` baixa o grupo.

Você pode [ler um grupo em outro Worker](/docs/workspace/artifacts/#read-from-another-worker) e alterar o título ou o resumo do grupo com `leapmux artifact group revise <group> --worker <worker> --title "Final results"`. Publique os arquivos em uma aba do Worker que armazena o grupo.

A [referência dos comandos de artefato](/docs/reference/commands/artifacts/) lista todas as opções e o formato de um manifesto que dá a cada arquivo o próprio título.

## Páginas relacionadas {#related}

- [Artefatos](/docs/workspace/artifacts/#limits): versões, citações, exportações e todos os limites.
- [Resolver problemas de artefatos](/docs/troubleshooting/artifacts/): um grupo grande demais e uma versão que o LeapMux recusa.
