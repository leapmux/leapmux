---
title: "Encontrar um ponto em um chat longo"
description: "Encontre os seus prompts, os erros e a primeira mensagem nova em um chat longo com o cabeçalho, a estrutura de tópicos, o trilho de rolagem e os atalhos."
type: docs
weight: 7
source_blob: 4bfc12d18c7a51a4a74ed76be7343c95b973a64f
---

Esta página mostra como encontrar um ponto em um chat longo: um dos seus prompts, um erro ou a primeira mensagem que é nova para você. Tudo isso funciona no chat inteiro, inclusive nas mensagens antigas que o navegador ainda não carregou.

O LeapMux marca os pontos importantes de um chat. Cada um deles é um *ponto de referência*: os seus prompts e respostas, o fim de cada turno, os erros, os relatórios de subagentes e as compactações do contexto.

{{< video-clip src="transcript-navigation" alt="Ponteiro se move sobre o trilho de rolagem e abre uma lista dos pontos próximos, clica em um deles para ir até lá, navega entre os prompts com os botões de seta do cabeçalho, abre a estrutura de tópicos, filtra por Needs you e volta com o botão Back" caption="Vá até um ponto com o trilho de rolagem, navegue entre os prompts com o cabeçalho, filtre a estrutura de tópicos e volte." >}}

## Navegar entre os seus prompts {#move-between-your-prompts}

O cabeçalho acima do chat mostra o prompt ao qual pertencem as mensagens na tela. Quando vários turnos ocorreram após um mesmo prompt, ele também mostra o turno, como `turn 2 of 3`. Há três botões na extremidade direita dele:

- **Previous Prompt** (seta para cima) e **Next Prompt** (seta para baixo) vão de um prompt a outro, um por vez. As teclas são `⌥⌘↑` / `Ctrl+Alt+↑` e `⌥⌘↓` / `Ctrl+Alt+↓`. Depois do último prompt, a seta para baixo leva ao fim do chat.
- **Go Back in Chat** (seta curva, `⌥⌘B` / `Ctrl+Alt+B`) volta ao ponto em que você estava antes de começar a saltar pelo chat, enquanto o comando global **Go Back** (`⌘[` / `Alt+←`) volta um salto por vez. **Go Back in Chat** fica verde-azulado quando há um ponto ao qual voltar.

Com `⌥⌘E` / `Ctrl+Alt+E`, você vai para o próximo erro. A página [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/) lista todas as teclas de um chat e explica como mudá-las.

## Pesquisar e filtrar com a estrutura de tópicos {#search-and-filter-with-the-outline}

Clique no cabeçalho ou pressione `⌥⌘O` / `Ctrl+Alt+O` para abrir **Outline** (a estrutura de tópicos). Ela lista os seus prompts, com os mais recentes primeiro. Clique em uma linha para ir até lá.

{{< screenshot src="transcript-outline-panel" alt="Estrutura de tópicos sobre a parte direita de um chat, com 21 prompts, os filtros All, Needs you, Errors e Reports, o campo Filter prompts e uma lista de prompts com o horário, a duração e o número de turnos de cada um" caption="A estrutura de tópicos lista cada prompt com o horário, a duração e os turnos." >}}

- Para encontrar um prompt pelo texto, digite em **Filter prompts**.
- Para ver o que aconteceu depois de um prompt, clique na seta ao lado dele.
- Para ver apenas alguns pontos de referência, escolha um filtro:
  - **Needs you** mostra os turnos concluídos, interrompidos e com falha e os erros do agente.
  - **Errors** mostra o que falhou: turnos, etapas individuais e erros do agente.
  - **Reports** mostra os relatórios de subagentes.

Uma compactação do contexto aparece em **All**, abaixo do prompt que a antecedeu.

Em um celular e em um tile estreito, a estrutura de tópicos ocupa toda a largura do chat. Toque fora dela para fechá-la.

## Navegar entre os títulos de uma mensagem {#jump-between-headings-in-a-message}

Uma mensagem longa em Markdown, um plano, um relatório ou um artefato Markdown incorporado com dois ou mais títulos exibe um botão flutuante **Show Table of Contents** no canto superior direito. Clique nele para abrir o painel **Contents**, acompanhar o título ativo enquanto você rola a mensagem e ir diretamente para qualquer seção. Clique em **Minimize Table of Contents** ou pressione `Escape` para recolhê-lo novamente.

## Ir até um ponto com o trilho de rolagem {#jump-with-the-scroll-rail}

O trilho de rolagem é a borda direita de um chat mais longo que o tile. O LeapMux oculta o trilho enquanto o chat não se move. Ele aparece quando você rola o chat ou move o ponteiro até a borda direita. O trilho mostra o chat inteiro com pequenas marcas:

| Marca | O que mostra |
| --- | --- |
| Quadrados à direita (verde-azulado) | Os seus prompts e as suas respostas. |
| Quadrados à esquerda | Turnos que foram concluídos (verde), que foram interrompidos (âmbar) ou que falharam (vermelho), e erros do agente (vermelho). |
| Sombreado no meio | Outros eventos, como relatórios de subagentes e etapas com falha. |
| Linha curta | Um novo dia começa aqui. |
| Linha verde-azulada com um pequeno círculo | O ponto em que você parou de ler. |
| Bloco cinza | A parte do chat que está na tela. |

{{< screenshot src="transcript-scroll-rail-lens" alt="Chat longo com marcas ao longo da borda direita e uma lista ao lado do ponteiro que mostra dois prompts e dois turnos concluídos com os respectivos horários" caption="Uma lista dos pontos de referência próximos do ponteiro é aberta ao lado do trilho de rolagem." >}}

Com um mouse:

1. Mova o ponteiro até a borda direita do chat. O trilho de rolagem aparece, e uma lista mostra os pontos de referência próximos do ponteiro.
2. Clique em uma linha da lista para ir até lá. Enquanto o ponteiro está sobre a lista, a roda do mouse a percorre uma linha por vez.

Em uma tela sensível ao toque ou com o botão do mouse pressionado:

1. Em uma tela sensível ao toque, role um pouco o chat. Com isso, o trilho de rolagem aparece por cerca de um segundo.
2. Pressione o trilho e arraste para cima ou para baixo. O chat ainda não se move.
3. Quando muitos pontos de referência estiverem próximos uns dos outros, arraste para o lado, para longe do trilho. A lista passa a mostrar **Fine steps**, e cada movimento percorre uma distância menor.
4. Solte para ir até a linha selecionada. Para ficar onde está, solte em **Stay here**.

Arraste o bloco cinza para rolar como em uma barra de rolagem normal.

## Continuar de onde você parou de ler {#continue-where-you-stopped-reading}

O LeapMux se lembra de até onde você leu em cada aba de agente. Quando você volta depois de 10 minutos ou mais e há mensagens novas, o cabeçalho mostra o botão **New since** com o horário. Clique nesse botão para ir até a primeira mensagem nova. O **×** ao lado remove a marca.

{{< screenshot src="transcript-read-position" alt="Chat com um botão no cabeçalho que mostra New since e um horário, uma linha verde-azulada no trilho de rolagem e um divisor com o mesmo texto acima do primeiro prompt novo" caption="A mesma marca está no cabeçalho, no chat e no trilho de rolagem." >}}

Uma linha com o mesmo texto separa as mensagens antigas das novas no chat e na estrutura de tópicos. Um workspace arquivado não mostra essas marcas.

## Usar a linha de comando {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) lista os mesmos pontos de referência para um script. [`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) pesquisa no texto dos chats.

## Páginas relacionadas {#related}

- [Conversar com um agente](/docs/agents/chat/): chamadas de ferramentas, imagens e subagentes no chat.
- [Artefatos](/docs/workspace/artifacts/): volte de um artefato salvo para a mensagem dele.
- [Abas que precisam de você](/docs/workspace/attention/): encontre, em qualquer workspace, o agente que está à sua espera.
