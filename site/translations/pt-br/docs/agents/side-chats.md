---
title: "Perguntar em um chat paralelo"
description: "Pergunte a um agente de programação à margem da conversa, veja como ele encontrou a resposta, escolha o modelo e encontre a pergunta novamente."
type: docs
weight: 3
source_blob: 0cbd64a3e666defed2f9c306cb95d4288f0ae576
---

Um chat paralelo responde a uma pergunta sem alterar a conversa. O agente continua o turno, e a sua pergunta e a resposta ficam fora do histórico da conversa e da fila de entrada dele.

## Fazer uma pergunta {#ask-a-question}

1. Selecione algo que você não entende: texto em um chat, linhas de um arquivo ou de um diff, uma parte de um artefato ou a saída de um terminal.
2. Clique em **Ask in Side Chat…** na pequena barra de ferramentas que aparece. Um cartão é aberto acima ou abaixo do texto selecionado, onde houver espaço suficiente. Em um arquivo ou em um diff, o cartão é aberto abaixo das linhas selecionadas.
3. Escreva a sua pergunta e clique em **Ask**. Abaixo da resposta, você pode fazer uma pergunta de acompanhamento.

{{< screenshot src="side-chat-selection" alt="Texto selecionado na resposta de um agente. O rótulo do último botão da pequena barra de ferramentas acima do texto diz Ask in Side Chat e mostra o nome do agente." >}}

Para perguntar sobre o trabalho de um agente sem selecionar nada, digite `/btw <question>` no composer dele e envie a pergunta, ou clique em **/btw** abaixo do composer. Nesse caso, o cartão é aberto acima do composer. O menu de uma mensagem, o menu do objetivo de uma sessão e a caixa de um [elemento selecionado em uma página](/docs/workspace/browser/#ask-about-an-element) também têm a opção **Ask in Side Chat…**.

Em uma [aba de Computer](/docs/workspace/computer/#ask-about-an-element), use **Point & Ask** para clicar em um elemento ou selecionar uma região. Para abrir o cartão ao lado da seleção, clique em **Ask in Side Chat…**. O cartão inclui a sua observação e, conforme a seleção, a descrição do elemento ou o texto reconhecido na região. O chat paralelo não recebe nenhuma imagem. Mesmo quando o agente está no controle, o chat paralelo não pode assumir o controle, capturar a tela nem gravar a área de trabalho.

{{< screenshot src="side-chat" alt="Chat paralelo acima do composer de um agente. Ele mostra a pergunta, a resposta e os botões para copiar a resposta e para colá-la no chat, enquanto o agente trabalha." >}}

## Ler a resposta {#read-the-answer}

Abaixo de cada resposta, você encontra estes botões:

- **Copy** coloca a resposta na sua área de transferência.
- **Paste into Chat** adiciona a resposta ao rascunho da sua mensagem no composer.
- **Add as Comment** inicia um [rascunho de comentário](/docs/guides/review-a-change/) sobre o texto que você selecionou. Você pode alterar o comentário antes de salvá-lo. Um chat paralelo sem uma seleção, como o que é iniciado com `/btw`, não tem esse botão.

Enquanto o chat paralelo trabalha, o cartão mostra o que ele faz no momento, como o arquivo que está lendo. Um botão acima da resposta indica o número de etapas, como **3 steps**. Clique nele para ver os raciocínios, as observações e cada arquivo que o chat paralelo leu. Se houver um número muito grande de etapas, o Worker deixa de salvá-las, e o cartão informa isso. As etapas ficam no chat paralelo pelo mesmo tempo que a resposta. Os botões abaixo da resposta usam somente a resposta.

{{< screenshot src="side-chat-steps" alt="Chat paralelo flutuante acima da mensagem que ele cita. As etapas abertas mostram um raciocínio, uma observação e um arquivo que o chat paralelo leu. A resposta está abaixo das etapas, e o cartão não cobre nem a mensagem nem o composer." >}}

Um clique fora do cartão não fecha o cartão. Recarregar a página fecha todos os cartões, e um novo `/btw` substitui o cartão acima do composer. Você encontra esses chats paralelos novamente na aba **Side Chats**. Para abrir nessa aba o chat paralelo de um cartão, clique em **Open in Side Chats** no título do cartão. Com isso, um cartão flutuante se fecha, e a aba mantém o texto que você não enviou.

Para mover um cartão flutuante, arraste o título dele; para redimensioná-lo, arraste uma borda ou um canto. Gire a roda do mouse sobre o título para tornar o cartão transparente, até o mínimo de 20% de opacidade.

A resposta continua mesmo que você feche o cartão, mude de aba ou recarregue a página. Quando o LeapMux é encerrado na máquina do agente ou exclui a pasta do agente, como a worktree dele, a resposta para. Clique em **Retry** para fazer a pergunta novamente. O LeapMux Desktop [pede confirmação antes de ser encerrado](/docs/machines/keep-agents-running/#the-window-the-app-and-the-computer) se um chat paralelo ainda estiver respondendo.

## Encontrar um chat paralelo novamente {#find-a-side-chat-again}

Na barra de abas, clique na seta ao lado dos botões de nova aba e escolha **Side Chats**. A aba lista os chats paralelos deste workspace em todos os Workers online, começando pelo que tem a pergunta mais recente. Para ver os chats paralelos de todos os workspaces, escolha **All**. Selecione um chat paralelo para lê-lo, fazer uma pergunta de acompanhamento ou excluí-lo. **Show in File**, **Show in Chat**, **Show Artifact** ou **Show Terminal** leva ao local a que a pergunta se refere.

{{< screenshot src="side-chats-tab" alt="Aba Side Chats. A lista à esquerda mostra quatro perguntas: uma sobre linhas de um arquivo, outra sobre uma mensagem do chat, outra sobre a saída de um terminal e outra feita com /btw. O lado direito mostra a conversa sobre o arquivo, o botão Show in File e o campo para uma pergunta de acompanhamento." >}}

O Worker mantém um chat paralelo por 30 dias após a última pergunta e depois o exclui. Um cartão aberto em um arquivo aparece em cada visualização que inclui a versão das linhas do cartão, como um diff e o arquivo no disco. Em uma visualização sem essa versão, a barra abaixo do arquivo mostra **1 side chat in another version**. Para ir até o cartão, clique em **Show** nessa barra. Quando as linhas de um cartão não contêm mais o texto que você selecionou, por exemplo, depois que o agente edita o arquivo, o cartão permanece na mesma linha e mostra **Anchor moved** e o texto selecionado.

## Quem responde {#who-answers}

Para cada pergunta, o LeapMux inicia uma sessão separada e somente leitura, da qual o seu agente não toma conhecimento. **About:**, no cartão, mostra o agente a que a pergunta se refere. Acima de um composer, é sempre o agente desse composer. A sessão trabalha na pasta desse agente e recebe as mensagens recentes dele. Se você selecionou texto, ela também recebe esse texto e as linhas ao redor dele. A sessão usa a configuração de somente leitura mais restritiva que existe para ela, e o Worker recusa todas as solicitações de aprovação da sessão.

Os dois menus ao lado de **About:** permitem escolher o modelo e o nível de esforço da sessão. Um novo chat paralelo começa com as configurações do seu agente, e uma pergunta de acompanhamento começa com as da última resposta. O modelo também pode ser de outro agente de programação, como o Codex para uma pergunta sobre um agente do Claude Code. Nesse caso, a pergunta usa o plano ou o crédito desse agente de programação. A linha abaixo de cada resposta mostra o modelo que respondeu e o nível de esforço dele. As configurações do seu agente nunca mudam.

{{< screenshot src="side-chat-models" alt="Menu de modelos em um chat paralelo. O menu lista os agentes de programação. Abaixo do Claude Code, mostra os modelos, com uma marca de seleção ao lado de Sonnet." >}}

- Você pode escolher outro agente em **About:**. Uma pergunta de acompanhamento precisa de um agente no Worker que guarda o chat paralelo.
- Um agente em um Worker diferente daquele em que está o arquivo recebe o texto selecionado, mas não as linhas ao redor dele.
- O Hermes não pode responder, porque roda em um gateway compartilhado, e não em uma sessão própria. Para uma pergunta sobre um agente do Hermes, o aplicativo escolhe outro agente de programação na mesma máquina. Na linha de comando, escolha um com `--provider`.
- Um chat paralelo pode ter no máximo 50 perguntas, e um Worker responde a no máximo quatro perguntas ao mesmo tempo.

Na linha de comando, o proprietário do Worker pode rodar `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` e `--effort` permitem escolher o agente de programação, o modelo e o nível de esforço da resposta.

## Páginas relacionadas {#related}

- [Conversar com um agente](/docs/agents/chat/): envie mensagens e arquivos e acompanhe o que o agente faz.
- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): leia um diff e envie as suas observações ao agente.
