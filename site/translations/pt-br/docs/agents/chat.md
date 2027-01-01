---
title: "Conversar com um agente"
description: "Envie mensagens e arquivos a um agente, interrompa o turno, leia diffs e chamadas de ferramentas, acompanhe objetivos e subagentes e mude o modelo."
type: docs
weight: 2
source_blob: b84415b4f6a395ace0e5c9ecb5dcdc1573a286c0
---

Esta página mostra como enviar mensagens e arquivos a um agente, como interrompê-lo, como ler o trabalho dele e como mudar as configurações dele.

{{< screenshot src="coding-agent-chat" alt="Aba de agente com o diff de um arquivo Go, um comando de teste abaixo dele, uma solicitação de aprovação com os botões Deny e Allow acima do composer e a barra de status com o branch, o modelo, o nível de esforço e o modo" caption="Um agente alterou um arquivo e agora pede permissão antes de rodar os testes." >}}

## Enviar uma mensagem {#send-a-message}

O composer é a caixa de mensagem abaixo do chat. Digite a sua mensagem e pressione `⌘Enter` / `Ctrl+Enter` ou clique em **Send**. O agente inicia um turno: o trabalho que vai da sua mensagem até a última resposta dele.

- O composer formata o Markdown enquanto você digita, como `**bold**`, listas e blocos de código. `Enter` inicia uma nova linha. Comandos e código, como `cp ~/a ~/b` ou `*.ts`, permanecem como você os digita, e o agente recebe exatamente esses caracteres.
- Para enviar apenas com `Enter`, abra o menu **+** do composer e desative **Send with ⌘⏎** (**Send with Ctrl+⏎** no Windows e no Linux). A página [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/) lista todas as teclas do composer.
- Uma mensagem que começa com `/` roda um comando do agente. Dois comandos funcionam em todos os agentes: `/clear` inicia uma nova sessão na mesma aba, com o contexto vazio, e `/compact` pede ao agente que resuma a conversa para liberar contexto. O chat mantém as mensagens anteriores.
- Digite `/`, `$` (nos agentes que usam esse prefixo, como o Codex), `@`, `:` ou `&` no composer para abrir o preenchimento automático de skills, elementos e arquivos do workspace, códigos curtos de emoji e caracteres Unicode. Você também pode pressionar `⇧⌘P` / `Ctrl+Shift+P` e digitar `/` para encontrar e preparar ou rodar uma skill pela paleta de comandos.
- `@` encontra uma aba, um workspace ou um arquivo pelo nome. A partir de dois caracteres, também [pesquisa](/docs/workspace/search/) o conteúdo dos artefatos, da memória compartilhada e das automações no Worker do agente.
- Para inserir um emoji, pressione `⇧⌘.` / `Ctrl+Shift+.` ou escolha **Insert Emoji** na paleta de comandos. Para inserir um caractere Unicode, pressione `⌥⌘.` / `Ctrl+Alt+.` ou escolha **Insert Unicode Character**.
- Em um chat ou rascunho de agente, você também pode selecionar `/emoji` ou `/unicode` no preenchimento automático de comandos de barra. Se o agente oferecer uma skill com o mesmo nome, a skill terá prioridade. Nesse caso, para abrir o seletor, use o atalho ou o comando da paleta de comandos.
- No seletor, alterne entre **Emoji** e **Unicode**. Explore uma categoria ou pesquise pelo nome. Para caracteres Unicode, você também pode digitar um ponto de código, como `U+2192`, ou uma entidade, como `&middot;`. Clique em um resultado ou pressione `Enter` para inserir o caractere na posição do cursor ou substituir a seleção. O seletor e as sugestões de códigos curtos de emoji usam o mesmo tom de pele que você escolheu.
- Digitar um código curto de emoji completo, como `:laugh:`, ou uma entidade de caractere HTML visível, como `&middot;`, substitui o texto automaticamente pelo caractere correspondente. Pressione `Backspace` uma vez logo em seguida para restaurar o texto que você digitou. Você pode desativar isso em **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes**.

Você também pode enviar uma mensagem enquanto o agente trabalha. A página [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/) explica quando o agente a lê.

## Perguntar em um chat paralelo {#ask-in-a-side-chat}

Um chat paralelo responde a uma pergunta sem alterar a conversa. O agente continua o turno, e a sua pergunta e a resposta ficam fora do histórico da conversa e da fila de entrada dele.

1. Selecione algo que você não entende: texto em um chat, linhas de um arquivo ou de um diff, uma parte de um artefato ou a saída de um terminal.
2. Clique em **Ask in Side Chat…** na pequena barra de ferramentas que aparece. Um cartão é aberto acima do texto selecionado, ou abaixo dele quando não há espaço suficiente. Em um arquivo ou em um diff, o cartão é aberto abaixo das linhas selecionadas.
3. Escreva a sua pergunta e clique em **Ask**. Abaixo da resposta, você pode fazer uma pergunta de acompanhamento.

Para perguntar sobre o trabalho de um agente sem selecionar nada, digite `/btw <question>` no composer dele e envie a pergunta, ou clique em **/btw** abaixo do composer. Nesse caso, o cartão é aberto acima do composer. O menu de uma mensagem, o menu do objetivo de uma sessão e a caixa de um [elemento selecionado em uma página](/docs/workspace/browser/#ask-about-an-element) também têm a opção **Ask in Side Chat…**.

{{< screenshot src="side-chat" alt="Chat paralelo acima do composer de um agente. Ele mostra a pergunta, a resposta e os botões para copiar a resposta e para colá-la no chat, enquanto o agente trabalha." >}}

Abaixo de cada resposta, você encontra estes botões:

- **Copy** coloca a resposta na sua área de transferência.
- **Paste into Chat** adiciona a resposta ao rascunho da sua mensagem no composer.
- **Add as Comment** inicia um [rascunho de comentário](/docs/guides/review-a-change/) sobre o texto que você selecionou. Você pode alterar o comentário antes de salvá-lo. Um chat paralelo sem uma seleção, como o que é iniciado com `/btw`, não tem esse botão.

Enquanto o chat paralelo trabalha, o cartão mostra o que ele faz no momento, como o arquivo que está lendo. Um botão acima da resposta indica o número de etapas, como **3 steps**. Clique nele para ver os raciocínios, os comentários e cada arquivo que o chat paralelo leu. Se houver muitas etapas, o Worker deixa de salvá-las, e o cartão informa isso. As etapas ficam no chat paralelo pelo mesmo tempo que a resposta. Os botões abaixo da resposta usam somente a resposta.

Um clique fora do cartão não fecha o cartão. Recarregar a página fecha todos os cartões, e um novo `/btw` substitui o cartão acima do composer. Você encontra esses chats paralelos novamente na aba **Side Chats**. Para mover um cartão flutuante, arraste o título dele; para redimensioná-lo, arraste uma borda ou um canto. Gire a roda do mouse sobre o título para tornar o cartão transparente, até o mínimo de 20% de opacidade. A resposta continua mesmo que você feche o cartão, mude de aba ou recarregue a página.

### Encontrar um chat paralelo novamente {#find-a-side-chat-again}

Na barra de abas, clique na seta ao lado dos botões de nova aba e escolha **Side Chats**. A aba lista os chats paralelos deste workspace em todos os Workers online, começando pelo que tem a pergunta mais recente. Para ver os chats paralelos de todos os workspaces, escolha **All**. Selecione um chat paralelo para lê-lo, fazer uma pergunta de acompanhamento ou excluí-lo. **Show in File**, **Show in Chat**, **Show Artifact** ou **Show Terminal** leva ao local a que a pergunta se refere.

{{< screenshot src="side-chats-tab" alt="Aba Side Chats. A lista à esquerda mostra uma pergunta com o arquivo e as linhas dela. O lado direito mostra a conversa, o botão Show in File e o campo para uma pergunta de acompanhamento." >}}

O Worker mantém um chat paralelo por 30 dias após a última pergunta e depois o exclui. Um cartão aberto em um arquivo pertence a uma única versão do arquivo. Quando você visualiza outra versão, a barra abaixo do arquivo mostra **1 side chat in another version**. Para voltar, clique em **Show** nessa barra.

### Quem responde {#who-answers}

Para cada pergunta, o LeapMux inicia uma sessão separada e somente leitura, da qual o seu agente não toma conhecimento. **About:**, no cartão, mostra o agente a que a pergunta se refere. Acima de um composer, é sempre o agente desse composer. A sessão trabalha na pasta desse agente e recebe as mensagens recentes dele. Se você selecionou texto, ela também recebe esse texto e as linhas ao redor dele. A sessão usa a configuração de somente leitura mais restritiva que existe para ela, e o Worker recusa todas as solicitações de aprovação da sessão.

Os dois menus ao lado de **About:** permitem escolher o modelo e o nível de esforço da sessão. Um novo chat paralelo começa com as configurações do seu agente, e uma pergunta de acompanhamento começa com as da última resposta. O modelo também pode ser de outro agente de programação, como o Codex para uma pergunta sobre um agente do Claude Code. Nesse caso, a pergunta usa o plano ou o crédito desse agente de programação. A linha abaixo de cada resposta mostra o modelo que respondeu e o nível de esforço dele. As configurações do seu agente nunca mudam.

- Você pode escolher outro agente em **About:**. Uma pergunta de acompanhamento precisa de um agente no Worker que guarda o chat paralelo.
- Um agente em um Worker diferente daquele em que está o arquivo recebe o texto selecionado, mas não as linhas ao redor dele.
- O Hermes não pode responder, porque roda em um gateway compartilhado, e não em uma sessão própria. Para uma pergunta sobre um agente do Hermes, o LeapMux escolhe outro agente de programação na mesma máquina.
- Um chat paralelo pode ter no máximo 50 perguntas, e um Worker responde a no máximo quatro perguntas ao mesmo tempo.

Na linha de comando, o proprietário do Worker pode rodar `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` e `--effort` permitem escolher o agente de programação, o modelo e o nível de esforço da resposta.

## Anexar arquivos {#attach-files}

Use uma destas formas:

- Abra o menu **+** e escolha **Attach File…**.
- Cole uma imagem ou um arquivo no composer.
- Arraste arquivos para o chat.

O texto e os arquivos de uma mensagem podem somar no máximo 10 MiB, com no máximo 100 arquivos. Um agente pode ter um limite menor. O LeapMux avisa quando o agente não consegue ler um tipo de arquivo. A [matriz de recursos](/docs/reference/agent-feature-matrix/) mostra quais agentes leem arquivos de texto, imagens, PDFs e outros arquivos.

Quando você [responde a uma pergunta](/docs/agents/permissions/#answer-a-question), ou recusa uma ação ou um plano, pode anexar arquivos de qualquer tipo.

### Como um agente lê um PDF {#how-an-agent-reads-a-pdf}

Alguns agentes, como o Codex, não conseguem receber um PDF. Para esses agentes, o LeapMux salva o PDF na máquina do agente e informa o caminho a ele. Em seguida, o agente abre o arquivo com as próprias ferramentas e pode pedir a sua permissão.

O LeapMux também salva cada arquivo que você anexa a uma resposta ou a uma recusa, para todos os agentes, e informa o caminho ao agente.

O LeapMux salva o arquivo em `.leapmux/uploads/`, na raiz da worktree do Git. Fora do Git, usa o diretório de trabalho do agente.

- Outros programas da mesma conta do sistema operacional podem ler o arquivo.
- O LeapMux tenta fazer com que o Git ignore a pasta. Confira as alterações preparadas (staged) antes de fazer commit.
- O arquivo permanece salvo depois que você fecha a aba. Exclua-o quando nenhuma sessão precisar dele. Uma mensagem anterior que aponta para um arquivo excluído deixa de funcionar.

## Interromper o agente {#stop-the-agent}

Clique em **Interrupt** no composer. O agente encerra o turno, e o chat e os arquivos alterados permanecem como estão. Enquanto o agente aguarda a sua aprovação, a mesma ação fica no botão quadrado no canto da solicitação de aprovação.

Uma interrupção também pausa a fila do agente, para que nenhuma mensagem em espera inicie um novo turno. Com isso, o botão **Send** passa a mostrar **Queue**, e uma nova mensagem também espera. Clique em **Resume**, acima do composer, para enviar as mensagens em espera.

Se o agente continuar, clique em **Interrupt** novamente. Se isso não resolver, [reinicie o agente](/docs/agents/restart-and-fork/). A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) compara uma interrupção com as outras formas de parar um agente.

## Ler o que o agente faz {#read-what-the-agent-does}

O chat mostra cada mensagem do agente e cada chamada de ferramenta com o resultado: comandos, arquivos alterados, pesquisas e páginas da web. Um arquivo alterado aparece como um diff, no qual você pode alternar entre a visualização unificada e a dividida.

Passe o ponteiro sobre uma mensagem ou uma chamada de ferramenta para ver os botões dela, ou clique nela com o botão direito para abrir um menu:

- **Expand** mostra por inteiro uma saída longa, que no início aparece recolhida.
- **Quote** coloca o texto no composer, para que você possa responder a ele.
- **Copy Markdown** copia o texto de uma mensagem.
- **Copy Raw JSON** copia os dados originais do agente.

Links de menção (arquivos com `@`, abas, branches, entradas da memória compartilhada, artefatos e skills) aparecem como chips interativos nas mensagens. Passe o ponteiro sobre um chip para ver os detalhes dele, ou clique nele para abrir esse arquivo, essa aba, essa entrada da memória compartilhada ou os detalhes da skill.

Para ir até um prompt ou um erro, consulte [Encontrar um ponto em um chat longo](/docs/agents/transcript-navigation/).

### Imagens e diagramas {#images-and-diagrams}

Clique em uma imagem no chat para expandi-la. Use os controles de zoom ou faça o gesto de pinça. Arraste para mover a imagem. Para voltar ao chat, pressione `Esc`. Se a imagem for um link, clicar nela abre o destino do link.

**Copy Image** copia a imagem em formato PNG. Se a imagem for uma animação, o botão copia apenas um quadro. **Download Image** salva a imagem. Se a ferramenta retornar uma animação, o download inclui todos os quadros. Os dois botões aparecem no cabeçalho do visualizador expandido e nas abas de arquivo e de imagem.

Para manter uma imagem ao lado do chat, clique em **Open in Tab** no visualizador expandido. Essa opção está disponível para imagens nos resultados das ferramentas e para arquivos de imagem na máquina do agente. Se a ferramenta informar o caminho completo de um arquivo, a aba mostra o arquivo no disco.

Se uma imagem no resultado de uma ferramenta tiver mais de 5,25 MiB, o LeapMux mostra um espaço reservado. O LeapMux não carrega uma imagem de um endereço da web. Ele mostra um link.

Em um diagrama Mermaid, clique em **Expand Diagram**. No cabeçalho, use **Copy Source** para copiar o texto do diagrama ou **Download SVG** para baixar o desenho. **Open in Tab** abre o diagrama da conversa. Para salvar uma versão, clique em **Turn into Artifact** no chat. Para gerenciar as versões salvas, consulte [Artefatos](/docs/workspace/artifacts/).

## Acompanhar objetivos, tarefas pendentes e subagentes {#follow-goals-to-dos-and-subagents}

Duas seções da barra lateral direita mostram o trabalho do agente ativo. Cada uma aparece quando tem algo para mostrar. Enquanto o agente trabalha, o fim do chat também mostra contadores, como `2 background tasks`. Clique em um deles para ver a mesma lista.

{{< screenshot src="agent-goals-subagents" alt="Seção Goals & To-dos com o botão Set a Goal, uma tarefa em andamento, uma tarefa pendente e uma tarefa concluída" caption="Goals & To-dos mostra o plano do agente enquanto ele trabalha." >}}

**Goals & To-dos** contém duas coisas:

- **A lista de tarefas pendentes:** as etapas que o agente escreveu para si mesmo.
- **O objetivo da sessão:** uma meta que o agente verifica após cada turno e na qual trabalha até cumpri-la. Clique em **Set a Goal**. O menu do objetivo oferece **Pause**, **Resume**, **Replace Goal…** e **Clear Goal**, quando o agente os aceita. Nem todo agente oferece esse recurso.

**Background tasks** lista os subagentes, os comandos em segundo plano e os fluxos de trabalho do agente. Também lista os outros agentes que são abas filhas desta aba. Clique em um subagente para ler o chat dele em uma aba própria. Você pode fechar essa aba e abri-la novamente pela lista.

Alguns agentes aceitam mensagens na aba de um subagente. Nos demais, a aba é somente leitura. A [matriz de recursos](/docs/reference/agent-feature-matrix/) mostra quais agentes as aceitam.

## Mudar as configurações durante uma sessão {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="Menu + do composer aberto, com Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, o branch, Agent Info, Restart Agent, Smart permissions, Bypass permissions e as opções Send with, Send and Steer e Show Status Bar" caption="O menu + contém todas as configurações do agente." >}}

A barra de status abaixo do composer mostra o branch, o modelo, o nível de esforço e o modo do agente. Clique em um deles para mudá-lo. O menu **+** contém as mesmas configurações e todas as outras, e também funciona quando **Show Status Bar** está desativada.

Você também pode mudar uma configuração pelo teclado, no composer de um chat ou de um rascunho de agente:

- **Digite o valor.** `/opus`, `/xhigh` ou `/bypass` encontra a opção com esse nome. Pressione `Enter` para aplicá-la.
- **Digite primeiro a configuração.** Digite `/model`, `/effort` ou `/permissions` e pressione `Enter` para abrir a lista das opções dela. Continue digitando para pesquisar na lista, por exemplo `/model opus`.
- **Ative ou desative o modo Plan** com `/plan`.

O popup mostra apenas as configurações que o agente tem. Alguns agentes também têm outras configurações, como `/mode`. O LeapMux remove o comando digitado e não envia nenhuma mensagem, e o prompt depois do comando permanece. Se o agente tiver um comando próprio com o nome de uma configuração que você pode mudar, como `/model`, o LeapMux mostrará a configuração no lugar do comando.

A [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) encontra as mesmas configurações.

A maioria das alterações é aplicada imediatamente. Para algumas configurações, o LeapMux reinicia o programa do agente, e a conversa continua.

**Agent Info**, no menu **+**, mostra a sessão e o quanto do contexto está ocupado. No Claude Code, 100% é o tamanho em que ele compacta o contexto, e não toda a janela de contexto. Quando o agente os informa, **Agent Info** também mostra os limites de uso e o custo da sessão.

A página [Permissões e aprovações](/docs/agents/permissions/) explica o modo, **Smart permissions** e **Bypass permissions**.

### Nível de esforço {#effort}

O nível de esforço define o quanto o modelo pensa antes de responder. Um novo agente usa o nível da própria configuração. Nesse caso, a barra de status mostra, por exemplo, **Low (configured)**, ou **Configured** quando o agente não informa um nível. Quando você altera essa configuração, o agente segue a alteração.

Quando você escolhe um nível, ele é mantido. **Auto** também é uma escolha: usa o nível de esforço padrão do modelo, e não o nível da sua configuração. O Pi e o Oh My Pi dão a **Auto** um significado próprio, que as [páginas desses agentes](/agents/) explicam. Se você mudar para um modelo que não tem o nível escolhido, a configuração do agente volta a decidir.

## Usar a linha de comando {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` mostra os agentes e os IDs deles. Consulte [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) e [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set).

## Páginas relacionadas {#related}

- [Enfileirar, agendar e enviar mensagens durante o turno](/docs/agents/input-queue/): envie mensagens enquanto o agente trabalha.
- [Permissões e aprovações](/docs/agents/permissions/): responda às solicitações do agente.
- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): leia um diff e envie as suas observações ao agente.
