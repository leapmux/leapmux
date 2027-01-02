---
title: "Enfileirar, agendar e enviar mensagens durante o turno"
description: "Envie mensagens enquanto um agente trabalha: para o turno em andamento, para a fila ou em um horário agendado. Pause a fila e corrija uma mensagem com falha."
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

Você pode enviar mensagens a um agente enquanto ele trabalha. Esta página explica quando o agente as lê e como mudar isso.

| Quando o agente deve ler a mensagem | Faça isto |
| --- | --- |
| Agora, durante o turno em andamento | Pressione `⌘Enter` / `Ctrl+Enter` ou clique em **Send** |
| Depois que o turno terminar | Pressione `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| Em um determinado horário | Clique no botão de calendário ao lado de **Send** |
| Somente depois que você permitir | Clique em **Pause Queue** |

Essas são as teclas padrão. A página [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/) mostra as teclas que valem quando você muda as configurações do composer.

## Enviar uma mensagem enquanto o agente trabalha {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="Mensagem complementar entra na fila enquanto o agente trabalha, sobe de posição, é editada e depois vai para o turno em andamento com Steer" caption="Coloque uma mensagem na fila, mova-a para cima, edite-a e envie-a para o turno em andamento." >}}

*Orientar* o agente (em inglês, *steer*) é enviar uma mensagem para o turno em andamento. O agente a lê na próxima etapa e não perde o trabalho que já fez. Oriente o agente para corrigi-lo ou para acrescentar um detalhe.

A *fila de entrada* é a lista de mensagens em espera. A primeira mensagem inicia um novo turno quando o turno anterior já terminou e nenhuma tarefa em segundo plano do agente está em execução. Use a fila para a próxima tarefa.

1. Digite a sua mensagem enquanto o agente trabalha.
2. Para orientar o agente, pressione `⌘Enter` / `Ctrl+Enter`. A mensagem aparece no chat.
3. Se preferir colocar a mensagem na fila, pressione `⌥⌘Enter` / `Ctrl+Alt+Enter`. A mensagem aparece na lista acima do composer, com a indicação **Queued**.

**Send and Steer**, no menu **+** do composer, inverte as duas combinações de teclas. Quando você desativa essa opção, `⌘Enter` / `Ctrl+Enter` coloca a mensagem na fila, e a combinação com `⌥` / `Alt` orienta o agente.

O LeapMux mantém a fila na máquina do agente. As mensagens permanecem quando você recarrega a página, abre o LeapMux em outro dispositivo ou reinicia o LeapMux.

Na linha de comando, `leapmux agent send` envia a mensagem para o turno em andamento, como `⌘Enter` / `Ctrl+Enter` faz por padrão no aplicativo. Se o agente não puder receber a mensagem nesse momento, ela espera na fila. Nesse caso, a saída informa o motivo e indica qual comando faz a mensagem chegar mais cedo ao agente.

Estas opções mudam a entrega:

- `--queue` coloca a mensagem na fila, e o agente a lê depois do turno em andamento.
- `--at +10m` agenda a mensagem.
- `--steer` falha se o turno em andamento não puder receber a mensagem. Nesse caso, a mensagem espera na fila.
- `--preempt` interrompe o turno em andamento e envia a mensagem em seguida. Essa opção funciona com todos os agentes, e o trabalho não concluído nesse turno é perdido.

Com `--wait`, o comando aguarda a resposta à sua mensagem. Essa mensagem entra na fila, a menos que você adicione `--steer` ou `--preempt`.

## Alterar as mensagens em espera {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="Três mensagens na fila acima do composer. Duas têm os botões Move Up, Move Down, Edit, Delete e Steer. A terceira está agendada e mostra a data e o horário. O composer mostra Pause Queue, Interrupt, o botão de calendário e Send" caption="A fila de entrada fica acima do composer. A última mensagem está agendada." >}}

Cada mensagem na fila tem estes controles:

| Controle | O que faz |
| --- | --- |
| **Steer** | Envia a mensagem para o turno em andamento. |
| **Move Up**, **Move Down** | Muda a ordem. Você também pode arrastar a mensagem. |
| **Edit** | Coloca a mensagem de volta no composer, onde você muda o texto ou o horário dela. |
| **Take Over** | Substitui **Edit** enquanto uma mensagem da fila já está em um composer, por exemplo, em outro dispositivo. |
| **Delete** | Remove a mensagem. Clique uma vez e clique novamente para confirmar. |

Com o composer vazio, `⌘Enter` / `Ctrl+Enter` envia para o turno em andamento a primeira mensagem que o agente pode receber. Quando a fila está pausada, esse atalho retoma a fila primeiro. Quando a mensagem mostra **Preempt** em vez de **Steer**, esse atalho faz o mesmo que **Preempt**. Consulte [A mensagem mostra Preempt em vez de Steer](#the-message-shows-preempt-and-not-steer).

Se um agente descartar uma mensagem enviada para o turno em andamento antes de lê-la, por exemplo, depois de uma interrupção, o LeapMux coloca a mensagem de volta na fila e informa isso no chat.

## Agendar uma mensagem {#schedule-a-message}

1. Digite a mensagem e clique no botão de calendário ao lado de **Send** (**Schedule Send**).
2. Escolha uma data e um horário e clique em **Schedule**.
3. Clique em **Send**.

{{< screenshot src="schedule-send-popover" alt="Pop-up com o campo Send not earlier than, uma data e um horário, e os botões Clear Schedule, Cancel e Schedule" caption="O horário usa o fuso horário do seu navegador." >}}

A mensagem espera na fila até esse horário. Depois, ela se junta às outras mensagens em espera; por isso, um turno ainda em andamento termina antes. A máquina do agente precisa estar ligada. Se ela estiver desligada nesse horário, a mensagem será enviada quando o LeapMux voltar a rodar nela.

## Pausar e retomar a fila {#pause-and-resume-the-queue}

Clique em **Pause Queue** quando quiser preparar mensagens sem enviá-las. O turno em andamento continua, o botão **Send** passa a mostrar **Queue**, e todas as novas mensagens esperam. **Resume Queue** coloca a fila em funcionamento novamente.

O LeapMux pausa a fila por conta própria nestes casos, e um aviso acima do composer informa o motivo:

- Você ou outro agente interrompeu o agente.
- O agente parou.
- O LeapMux foi reiniciado enquanto o agente trabalhava, por exemplo, para uma atualização.
- Uma mensagem não chegou ao agente ou talvez não tenha chegado.
- O agente precisa de um novo login. Consulte [Recuperar um login](#recover-a-login).
- Uma [execução de automação](/docs/automations/runs/) terminou. Uma mensagem de outro agente espera na fila até que você mesmo a retome.

Leia o motivo, confira as mensagens em espera e clique em **Resume** no aviso.

## Novas tentativas automáticas {#automatic-retries}

O LeapMux pode pedir a um agente que continue depois de um erro. Isso aparece como uma mensagem agendada na fila:

- **Auto-retry (usage limit):** O agente atingiu o limite do seu plano e informou quando o limite é redefinido. A mensagem é enviada pouco depois desse horário.
- **Auto-retry (server error):** Um erro temporário do serviço do modelo encerrou o turno. A mensagem é enviada após cerca de 10 segundos. Depois de mais erros, o LeapMux espera mais tempo, até cerca de 3 minutos.

Você pode editar ou excluir uma mensagem desse tipo como se fosse sua. Um turno bem-sucedido a remove. O LeapMux não limita o número de tentativas. Exclua a mensagem quando não quiser que o agente continue.

## Mensagens de outros agentes {#messages-from-other-agents}

Outro agente pode enviar uma mensagem com `leapmux agent send`. O chat e a fila mostram o ícone e o título da aba que a enviou. Você pode mover essa mensagem, enviá-la para o turno em andamento e excluí-la, mas não pode editá-la. Uma mensagem que começa com `/` roda como um comando, assim como uma mensagem sua que começa da mesma forma.

## Se algo der errado {#if-something-goes-wrong}

### Uma mensagem não chegou ao agente {#a-message-did-not-reach-the-agent}

A mensagem mostra **Failed** ou **Delivery uncertain**, e as mensagens seguintes esperam. Leia o erro na mensagem. Depois, clique em **Retry** (a seta circular) ou exclua a mensagem.

**Delivery uncertain** (entrega incerta) significa que o agente talvez tenha recebido a mensagem. Verifique primeiro o chat, porque uma nova tentativa pode enviar a mensagem pela segunda vez. O LeapMux pede que você confirme essa nova tentativa.

### Uma mensagem com um arquivo espera, embora você a tenha enviado para o turno em andamento {#a-message-with-a-file-waits-although-you-steered-it}

Estes agentes recebem apenas alguns tipos de arquivo durante um turno. Uma mensagem com outro tipo de arquivo espera o próximo turno.

- O Claude Code, o Grok Build, o ZCode e o Hermes recebem arquivos de texto e imagens.
- O Command Code recebe apenas arquivos de texto.

Para o ZCode e o Hermes, o LeapMux salva uma imagem enviada para o turno em andamento em `.leapmux/uploads/`, na raiz da worktree do Git, ou, fora do Git, no diretório de trabalho. Em seguida, o agente lê o arquivo.

### A mensagem mostra Preempt em vez de Steer {#the-message-shows-preempt-and-not-steer}

O agente não pode receber uma mensagem durante o turno neste momento, por exemplo, enquanto o GitHub Copilot compacta o contexto. A sua mensagem espera na fila. **Preempt** (preempção) faz dela a próxima mensagem que o agente lê:

- **Durante um turno:** O LeapMux interrompe o turno. O trabalho não concluído nesse turno é perdido.
- **Enquanto o agente compacta o contexto:** O LeapMux não interrompe a compactação. A mensagem mostra **Next, waiting for the compaction to end**. Quando a compactação termina e o turno continua, o LeapMux interrompe o turno.

Para cancelar uma preempção em espera, edite ou exclua a mensagem ou pause a fila. Quando você faz a preempção com outra mensagem, essa mensagem toma o lugar da primeira. Se o agente ainda não leu uma mensagem enviada para o turno em andamento, ele pode ler essa mensagem antes.

Duas combinações de teclas fazem o mesmo que **Preempt**:

- **Com o composer vazio:** `⌘Enter` / `Ctrl+Enter`. A combinação atua sobre a primeira mensagem que mostra **Preempt**.
- **Com texto no composer:** `⌥⌘Enter` / `Ctrl+Alt+Enter`, mas somente enquanto a opção **Send and Steer** está desativada. A combinação envia o seu texto e faz a preempção com ele.

### Recuperar um login {#recover-a-login}

Quando o Codex precisa de um novo login, a fila dele para, e um aviso acima do composer oferece **Recover Login**.

1. Faça login no Codex novamente na máquina que roda o agente.
2. Clique em **Recover Login** no aviso. Uma caixa de diálogo é aberta com **This tab** selecionado. Para incluir todas as abas do Codex nesta máquina que precisam do novo login, selecione **This Worker**. Para todas as suas máquinas, selecione **All Workers**.
3. Clique em **Recover Login** na caixa de diálogo. Isso interrompe o trabalho ainda em execução nessas abas e reinicia o agente com o novo login.

Depois disso, a fila continua, exceto quando você mesmo a pausou. Uma mensagem que falhou antes espera até você clicar em **Retry**.

### A fila não aceita mais mensagens {#the-queue-takes-no-more-messages}

Uma fila comporta no máximo 100 mensagens e 100 MiB de arquivos. Exclua uma mensagem ou espere até o agente ler uma.

## Páginas relacionadas {#related}

- [Conversar com um agente](/docs/agents/chat/): anexe arquivos e interrompa um turno.
- [Reiniciar, retomar e bifurcar](/docs/agents/restart-and-fork/): o que uma reinicialização faz com a fila.
- [Aguardar um agente em um script](/docs/cli/waits-and-events/): envie uma mensagem e leia a resposta pela linha de comando.
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue): leia e altere a fila pela linha de comando.
