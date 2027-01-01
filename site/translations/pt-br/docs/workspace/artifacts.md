---
title: "Artefatos"
description: "Guarde um plano, diagrama, relatório, tabela ou imagem de um agente. Compare versões, cite um trecho ao agente, exporte o artefato ou publique seus arquivos."
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

Um **artefato** é um resultado que você guarda, como um plano, um diagrama, uma tabela, um relatório ou uma captura de tela. Ele é aberto em uma aba própria e mantém todas as versões. Você pode encontrá-lo de novo mesmo depois de um chat longo ou de uma alteração do arquivo no disco.

## Obter um artefato de um agente {#get-an-artifact-from-an-agent}

1. Peça um resultado que você queira guardar, por exemplo:

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. Um cartão com o título aparece no chat. Clique em **Open in Tab**. Para uma página HTML, clique em **Preview**.
3. Leia o resultado e peça uma alteração ao agente.
4. O agente publica uma nova versão. Um botão como **View Version 2** aparece no cabeçalho da aba. Clique nele para ver a nova versão.

{{< screenshot src="interactive-artifacts" alt="Diagrama Mermaid em uma aba de artefato. O cabeçalho tem o menu de versões, as opções Preview e Source e botões para copiar, baixar e expandir o diagrama. Os controles de zoom ficam acima do desenho." caption="Esta é uma aba de artefato. O menu de versões ao lado do título lista todas as versões." >}}

Os agentes aprendem a publicar artefatos por meio das [skills do LeapMux](/docs/cli/agent-skills/).

### Guardar algo do chat {#keep-something-from-the-chat}

Um agente também pode desenhar diretamente na resposta. O LeapMux mostra diagramas Mermaid, tabelas, dados CSV e TSV e carrosséis, que contêm vários slides. Isso não exige nenhuma skill. Por exemplo:

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

Para guardar o desenho, clique em **Turn into Artifact** nele. Quando uma resposta posterior tiver uma versão melhor, clique em **Add as Version…** nela e escolha o artefato ao qual ela pertence.

### Guardar um arquivo ou uma página da web {#keep-a-file-or-a-web-page}

- **Um arquivo:** Abra-o na seção **Files** e clique em **Save as Artifact**. Escolha **Save as New Artifact** ou, para adicioná-lo a um artefato existente, **Add as Version…**. Se você já salvou o mesmo arquivo antes, o menu também oferece diretamente a próxima versão. Em um diff, clique primeiro em **Working** ou **HEAD**.
- **Uma página da web:** Em uma [aba de navegador](/docs/workspace/browser/), escolha uma ação de salvamento no menu **More** (`⋯`). Um download, um quadro de uma gravação e um elemento que você selecionou também têm um botão para salvar.

## Ler e comparar {#read-and-compare}

| Tipo | O que você pode fazer na aba |
| --- | --- |
| Markdown, tabela, carrossel, gráfico | Ler o conteúdo ou ver o código-fonte em **Source** |
| Diagrama Mermaid | Ajustar o zoom, mover e expandir o diagrama ou ver o código-fonte em **Source** |
| CSV e TSV | Ler como tabela. Valores como `0042` mantêm os zeros |
| Imagem e SVG | Ampliar, mover e comparar duas versões com **Compare** |
| PDF | Navegar pelas páginas e ampliar |
| HTML | Ver a página e rodar o script dela. Consulte [Artefatos HTML](#html-artifacts) |
| Qualquer outro arquivo | Ver o nome e o tamanho e baixar o arquivo |

- **Mudar a versão:** Abra o menu ao lado do título, como **Version 1**. A aba permanece na sua versão até que você escolha outra.
- **Comparar duas imagens:** Clique em **Compare**, escolha a outra versão e selecione **Swipe**, **Overlay** ou **Split**. Esse botão aparece quando uma imagem ou um SVG tem duas versões.
- **Navegar entre slides:** Em uma aba de carrossel ou no visualizador expandido, pressione `[` para ir ao slide anterior ou `]` para ir ao próximo.
- **Ajustar o zoom de uma imagem ou de um diagrama:** Mantenha `⌘` ou `Ctrl` pressionado e gire a roda do mouse, ou faça o gesto de pinça. Arraste para mover a imagem ou o diagrama.
- **Voltar ao chat:** Clique em **Message** para ver a mensagem que publicou o artefato.
- **Navegar entre títulos Markdown:** Em **Preview**, um artefato Markdown longo com dois ou mais títulos exibe um painel flutuante **Contents** no canto superior direito. Clique em um título para ir até ele, ou use **Minimize Table of Contents** e **Show Table of Contents** para recolher ou expandir o painel.

Uma imagem animada começa como uma imagem estática. Para iniciar a animação, clique em **Play**. Quando o seu sistema pede movimento reduzido, o botão fica desativado.

## Perguntar sobre uma parte {#ask-about-a-part-of-it}

1. Selecione uma parte do texto.
2. Clique em **Quote** na pequena barra de ferramentas.
3. O composer, a caixa de mensagem abaixo do chat, agora contém a citação. Escreva sua pergunta abaixo dela e envie a mensagem.

A citação informa de onde vem o texto:

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Uma citação de uma página da web também informa ao agente que o texto é um dado de uma página, e não uma instrução sua.

Para fazer uma pergunta que fique fora do chat do agente, clique em **Ask in Side Chat…** na mesma barra de ferramentas. A seção [Perguntar em um chat paralelo](/docs/agents/chat/#ask-in-a-side-chat) explica como.

## Exportar e criar links {#export-and-link}

- **Enviar a alguém:** Clique em **Export as HTML**. Você recebe um único arquivo, que abre em qualquer navegador web sem conexão de rede. Arquivos PDF, arquivos HTML e outros arquivos têm somente um botão de download.
- **Copiar uma imagem:** No cabeçalho, clique em **Copy Image** para copiar a imagem em formato PNG. Se a imagem for uma animação, o PNG contém apenas um quadro.
- **Obter um diagrama Mermaid:** Em **Preview**, clique em **Copy Source** no cabeçalho para copiar o texto ou em **Download SVG** para baixar o desenho. Para salvar o arquivo original, abra **More Artifact Actions** (`⋯`) e clique em **Download Original**.
- **Obter o arquivo original:** Clique em **Download Original** ou, para uma página HTML, em **Download HTML Source**.
- **Obter uma tabela para um documento:** Clique em **Copy as Markdown** em uma tabela CSV ou TSV.
- **Criar um link para uma versão:** Clique em **Copy Version Link**. O link abre somente na sua própria conta, portanto não serve para compartilhar. No modo Solo do LeapMux Desktop, esse botão aparece somente depois que você adiciona um endereço em **Preferences → Administration → Network Access**.

Em uma aba estreita, algumas ações passam para o menu **More Artifact Actions** (`⋯`).

## Encontrar um artefato novamente {#find-an-artifact-again}

A seção **Artifacts** da barra lateral direita lista o que você guardou neste workspace. Para ver os artefatos de todos os workspaces, escolha **All**. Você pode pesquisar e filtrar por tipo e por máquina.

Quando o workspace usa mais de um [Worker](/docs/machines/workers/), o ícone antes do título de cada artefato indica a qual Worker o artefato pertence. Passe o ponteiro sobre o ícone para ver o nome do Worker.

Para abrir a **Artifacts Library** com uma tabela que você pode ordenar, clique em **Expand to Tab**. Selecione linhas nela para ocultar vários artefatos de uma vez.

### Ocultar e excluir {#hide-and-delete}

Quando você fecha a aba de um artefato, ele permanece na lista. **Hide** o remove da lista, e **Undo**, na mensagem, o traz de volta. Mais tarde, ative **Show hidden** na biblioteca e clique em **Restore**. Os links no chat continuam funcionando.

O LeapMux exclui artefatos antigos para liberar espaço. Ele nunca exclui um artefato que uma mensagem ou uma aba aberta ainda usa; por isso, um artefato em um chat é mantido enquanto a mensagem dele existir. Duas regras se aplicam aos demais:

- **Um artefato publicado por um agente:** O LeapMux pode excluí-lo 7 dias depois da última versão.
- **Um artefato que você salvou ou que um terminal publicou:** Ele é mantido até que você o oculte. O LeapMux pode excluí-lo 7 dias depois que você o oculta.

## Grupos de artefatos {#artifact-groups}

Um **grupo de artefatos** reúne artefatos relacionados, como as capturas de tela e o relatório de uma execução de testes. Ele aparece como um único cartão no chat e como uma única linha na **Artifacts Library**, e abre como uma galeria. Cada artefato nele mantém as próprias versões. Consulte [Grupos de artefatos](/docs/workspace/artifact-groups/).

## Artefatos HTML {#html-artifacts}

Um artefato HTML é aberto como uma página sem scripts. Para rodar o script dela, clique em **Run Preview**; para encerrá-lo, clique em **Stop Preview**. O script roda em isolamento: ele não consegue acessar a rede, seus arquivos nem o LeapMux.

A pré-visualização é compatível com uma parte do HTML, do CSS e do JavaScript. Quando a página precisa de mais, como um canvas, WebGL ou um arquivo externo, uma mensagem informa por que a pré-visualização tem uma aparência diferente ou não pode rodar o script.

Nos dois casos, clique em **Open in Offline Browser Tab** na mensagem. Assim, a página roda em um navegador real, e um selo **Offline preview** mostra que a aba não tem conexão de rede. Nela, você também pode [apontar um elemento](/docs/workspace/browser/#ask-about-an-element) e enviá-lo a um agente.

A referência da skill [Publicar um artefato](/skills/leapmux-artifacts/references/artifact-authoring.md) lista todos os recursos de HTML, CSS e script compatíveis.

## Publicar com um comando {#publish-from-a-command}

Um agente usa estes comandos durante o próprio turno, e você pode usá-los em uma aba de terminal. Eles não funcionam no terminal Quake.

1. Publique um arquivo. O LeapMux identifica o tipo pelo nome do arquivo. Se um arquivo Markdown começa com um cabeçalho `# `, esse cabeçalho é o título do artefato.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   A resposta contém o `artifactId`. O artefato de um agente aparece como um cartão no chat. Um artefato de um terminal aparece na seção **Artifacts**.

2. Adicione uma versão depois de alterar o arquivo. Substitua `<artifact>` pelo `artifactId`.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. Verifique o resultado. A lista mostra a última versão de cada artefato.

   ```sh
   leapmux artifact list --json
   ```

Três regras são úteis em um script:

- **Título:** Uma página HTML, uma imagem ou um arquivo binário não fornece título. Informe um com `--title`, inclusive para cada nova versão. Sem essa opção, o título é o nome do arquivo.
- **Outro autor:** No Worker que armazena o artefato, qualquer aba de agente ou de terminal pode adicionar uma versão, mesmo que outra aba tenha publicado o artefato. Passe `--fork` para manter o original como está. Nesse caso, o comando cria um novo artefato com a versão 1.
- **Duas gravações simultâneas:** Passe `--base-revision` com o `revisionId` da última resposta. Nesse caso, o comando falha se alguém tiver publicado uma versão depois da sua.

Para publicar uma pasta inteira de uma vez, consulte [Publicar uma pasta com um comando](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command).

Para ler da entrada padrão, use `--input -` e informe o tipo com `--kind`. Para obter os bytes de um artefato, rode `leapmux artifact get <artifact> --output <file>`. A [referência dos comandos de artefato](/docs/reference/commands/artifacts/) lista todas as opções.

### Ler artefatos de outro Worker {#read-from-another-worker}

Os comandos `list`, `get` e `hide` procuram artefatos e grupos em todos os Workers online, mesmo quando você os roda em uma aba de agente ou de terminal. A lista mostra primeiro as alterações mais recentes. Cada linha indica o ID do Worker. Substitua `<artifact>` pelo ID de um artefato da lista.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

O comando salva `plan.md` na máquina em que você o roda. Uma aba não pode ler uma versão de um workspace arquivado. Um Worker pode [recusar chamadas de outra máquina](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

Para pesquisar em um único Worker, use `--worker <worker>` ou `--ssh <host>`. Se o mesmo ID de artefato ou de grupo aparecer em vários Workers, selecione um deles. Se um Worker não responder, um comando de leitura ainda pode retornar resultados com um aviso. Nesse caso, selecione o Worker que armazena o item antes de ocultá-lo ou restaurá-lo. Faça o mesmo antes de alterar o título ou o resumo de um grupo.

## Limites {#limits}

| Item | Limite |
| --- | --- |
| Tamanho de um artefato | 10 MiB |
| Tabela CSV ou TSV | 2.000 linhas, 128 colunas e 20.000 células |
| Imagem PNG, JPEG, GIF ou WebP | 8.192 pixels em cada lado e 16.777.216 pixels no total |
| Grupo de artefatos | 200 artefatos e 100 MiB, em no máximo 64 subgrupos e 8 níveis |
| Um comando que publica um grupo | 50 MiB |
| Miniatura em um cartão ou na galeria | 480 pixels no lado maior. Um SVG acima de 512 KiB mostra um ícone |

## Páginas relacionadas {#related}

- [Grupos de artefatos](/docs/workspace/artifact-groups/): uma galeria de artefatos relacionados.
- [Resolver problemas de artefatos](/docs/troubleshooting/artifacts/): falha em uma publicação, tabela, link ou pré-visualização de HTML.
- [Arquivos e diffs](/docs/workspace/files-and-diffs/): abra e salve um arquivo.
- [Modelo de confiança](/docs/security/trust-model/): onde o conteúdo fica e quem pode lê-lo.
