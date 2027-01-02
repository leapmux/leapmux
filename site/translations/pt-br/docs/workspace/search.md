---
title: "Pesquisa"
description: "Pesquise em chats, código, artefatos, memória compartilhada, rascunhos de comentários de revisão e automações nas suas máquinas, ou localize texto em uma aba."
type: docs
weight: 15
source_blob: 8c4f9f535b000a303dcc45ad2cd082d78f7925ce
---

O LeapMux indexa seus chats, artefatos e o código dos workspaces em cada Worker, e pesquisa diretamente na memória compartilhada, nos rascunhos de comentários de revisão e nas automações em cada Worker. Esta página explica como abrir a pesquisa global, acoplar o painel de pesquisa ao lado dos seus tiles, localizar texto dentro de uma aba, escrever filtros de consulta e gerenciar os índices locais.

## Abrir a pesquisa global {#open-global-search}

Pressione `⇧⌘F` no macOS ou `Ctrl+Shift+F` no Windows e no Linux para abrir **Global Search**. No Windows e no Linux, um terminal em foco usa `Ctrl+Shift+F` para localizar texto no terminal.

Você também pode abrir **Global Search** de outras duas formas:

- Abra a [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⇧⌘P` / `Ctrl+Shift+P`), digite qualquer texto e selecione **Search Everything for “…”**.
- Em um celular ou uma tela estreita, toque no botão **Search** na barra superior.

**Global Search** começa no escopo **This workspace**. Mude o seletor de escopo para **Everywhere** para pesquisar em todos os workspaces e Workers online.

- Use as abas de categoria (**All**, **Chats**, **Files**, **Artifacts**, **Memory**, **Reviews**, **Automations**) para focar em um tipo de resultado. **Chats** inclui tentativas anteriores de failover de abas abertas, marcadas como **Earlier attempt**, e **Reviews** encontra correspondências em rascunhos de comentários em arquivos, diffs, citações, artefatos, chats, terminais e nomes de arquivos anexados.
- Filtre por Worker ou alterne entre **Best match** e **Newest** nos menus ao lado do seletor de escopo.
- Use `↑` e `↓` para navegar pelos resultados e inspecionar o painel de pré-visualização.
- Pressione `Enter` para abrir o resultado selecionado. Pressione `⌘Enter` / `Ctrl+Enter` ou clique em **Dock Search** para mover os resultados para um painel acoplado ao lado dos seus tiles.

### Comparar pesquisas {#compare-searches}

Na pesquisa global ou no painel acoplado, clique em **Open in Tab** para copiar a consulta e os filtros dela para uma aba de pesquisa. Repita a ação com outra consulta e coloque as abas em tiles separados. Cada aba mantém os próprios resultados e a própria seleção. Quando você recarrega a janela, o LeapMux limpa as consultas e os resultados.

### Acoplar o painel de pesquisa ao lado dos seus tiles {#dock-search-beside-your-tiles}

O painel acoplado **Search** permanece local na janela atual e não altera o layout nos seus outros dispositivos.

- Arraste o divisor ao lado do painel acoplado para redimensionar o painel.
- Clique em **Previous** e **Next** (ou pressione `Shift+F4` e `F4`) para percorrer os resultados mantendo o arquivo, chat ou artefato ativo aberto ao lado da lista.
- Clique em **Close** para ocultar o painel acoplado.

## Localizar dentro de uma aba {#find-inside-one-tab}

Pressione `⌘F` no macOS ou `Ctrl+F` no Windows e no Linux para abrir a barra **Find** na aba ativa. No Windows e no Linux, um terminal em foco recebe `Ctrl+F` diretamente; pressione `Ctrl+Shift+F` para abrir **Find** nesse terminal.

Cada tipo de aba mantém a própria barra Find e as opções de correspondência (**Case**, **Whole Word** e **Regex**):

- **Chats:** Pesquisa em todo o histórico da conversa no Worker, inclusive mensagens que ainda não foram carregadas na área de rolagem e saídas recolhidas de ferramentas. As marcas de correspondência aparecem no trilho de rolagem, e clicar em **Search Everywhere** envia a sua consulta para **Global Search**.
- **Arquivos:** Pesquisa no arquivo inteiro no Worker e destaca as correspondências visíveis. Para arquivos maiores que 1 MiB, ir para uma correspondência distante carrega uma janela com números de linha ao redor dessa correspondência sem baixar o arquivo inteiro.
- **Artefatos:** Pesquisa em pré-visualizações renderizadas e em visualizações de texto ou código-fonte, inclusive texto UTF-8 válido armazenado em artefatos binários. Abrir uma versão histórica a partir de **Global Search** mantém essa versão exata fixada em vez de ir para a versão mais recente.
- **Terminais:** Pesquisa no histórico de rolagem (scrollback) e no buffer visível do terminal ativo sem tirar o foco do campo Find.

## Sintaxe de consulta {#query-syntax}

Palavras simples correspondem em todas as categorias indexadas. Adicione operadores para refinar a consulta:

| Operador | Exemplo | O que corresponde |
| --- | --- | --- |
| `"..."` | `"connection refused"` | Frase exata |
| `-term` | `oauth -mock` | Exclui documentos que contêm `term` |
| `type:` | `type:chat`, `type:code`, `type:artifact` | Uma categoria (`chat`, `code`, `artifact`, `memory`, `review`, `automation`) |
| `in:` / `part:` | `in:tool_output`, `part:prompt` | Partes específicas do histórico de um chat (`prompt`, `reply`, `thinking`, `plan`, `tool_call`, `tool_output`, `error`, `notification`) |
| `is:closed` | `retryDelay is:closed` | Inclui históricos da conversa de agentes fechados mantidos durante a janela de retenção de 7 dias |
| `is:archived` | `migration is:archived` | Inclui workspaces e abas arquivados |
| `versions:all` | `design versions:all` | Pesquisa em todas as versões históricas de artefatos, e não apenas na versão mais recente |
| `path:` | `path:backend/internal/` | Arquivos que correspondem a esse caminho ou padrão glob |
| `lang:` | `lang:go` | Arquivos escritos nessa linguagem |

Para restringir os resultados a um único Worker, use o menu **All Workers** ao lado do seletor de escopo. Palavras com dois-pontos isolados, como `http://localhost:4327` ou `std::vector`, continuam sendo termos de pesquisa literais.

### Pesquisa multilíngue e de código {#multilingual-and-code-search}

O LeapMux tokeniza e reduz palavras ao radical em nove idiomas: inglês, alemão, espanhol, francês, português, coreano, japonês, chinês simplificado e chinês tradicional. Ele também divide identificadores em camelCase e snake_case; assim, uma consulta por `retry` corresponde a `retryDelay` e `retry_delay`, e consultas mistas como `연결 retryDelay` funcionam sem sintaxe adicional.

## Gerenciar índices e privacidade {#manage-indexes-and-privacy}

Cada Worker cria e armazena os próprios índices de pesquisa locais (`search.db` e `search-code.db`) no diretório de dados dele. O Hub nunca vê suas consultas de pesquisa, seus resultados nem o conteúdo dos índices. Consulte [Modelo de confiança](/docs/security/trust-model/) para ver as garantias de armazenamento e eliminação de dados.

Abra **Preferences → Search** para inspecionar o status dos índices, ajustar as cotas de disco por Worker, pausar ou retomar a indexação em segundo plano, esquecer uma pasta indexada, reconstruir um índice ou excluir todos os dados locais de pesquisa em um Worker.

Você pode rodar as mesmas pesquisas e usar os mesmos controles de índice pela linha de comando com `leapmux search`. Consulte os [comandos de pesquisa](/docs/reference/commands/search/).
