---
title: "Execuções, limpeza e alterações feitas por agentes"
description: "Como funcionam as execuções de automação: limites de tempo, notificações, limpeza de worktrees e branches, confiança em pastas e restauração de alterações."
type: docs
weight: 3
source_blob: 2ab0b408ba3e47849bbba4b137c7b7e36d8f7c0a
---

Cada vez que uma automação começa, o LeapMux abre uma execução no workspace dessa automação. Esta página explica o que pertence a uma execução, como a limpeza trata os arquivos e branches dela, como funcionam as notificações e como revisar ou desfazer alterações feitas por um agente em uma automação.

## Inspecionar execuções {#inspect-runs}

Na barra lateral esquerda, cada automação tem a própria linha de workspace. Abra o menu **`⋯`** do workspace e escolha **Show Runs…** (ou clique em **Show Runs** em um cartão de automação em [Abas que precisam de você](/docs/workspace/attention/)) para abrir a visualização **Runs** na aba da automação.

{{< screenshot src="automations-in-the-sidebar" alt="Barra lateral esquerda com uma linha de workspace de automação, as abas das execuções dela e um cartão de alerta de automação abaixo de Workspaces" caption="Cada automação tem o próprio workspace na barra lateral e alertas abaixo de Workspaces." >}}

Se o workspace não tiver abas, clique no nome dele para abrir a aba da automação. Mesmo antes da primeira execução, **Runs** mostra a programação e o horário da próxima execução ou verificação. Para iniciar uma execução, clique em **Run Now**.

Para editar a automação, abra **Configuration**. Para comparar as alterações, abra **Versions**. Abra uma execução para ver o chat ou a saída do terminal em uma aba separada. Fechar a aba da automação não afeta a programação nem as execuções em andamento.

{{< screenshot src="automation-workspace" alt="Programação e próxima execução de Review Dependabot PRs na aba da automação" caption="Selecionar o workspace não inicia uma execução." >}}

{{< screenshot src="automation-runs" alt="Visualização Runs com as execuções recentes, o estado e o tempo decorrido de cada execução e os botões para abrir, parar, pausar ou rodar agora" caption="Inspecione execuções recentes, pause ou retome a automação ou inicie uma execução agora." >}}

O selo com o ícone de relógio mostra há quanto tempo a execução começou. Ele aparece na aba principal na barra lateral e na visualização **Runs**. Para ver o horário exato, passe o ponteiro sobre o selo.

Cada linha mostra o estado da execução, o que a iniciou (uma programação, uma verificação, um evento de webhook ou um início manual), quanto tempo ela levou e qualquer pasta ou branch que a limpeza manteve. Você também pode listar e inspecionar execuções com `leapmux automation runs <automation>` e inspecionar eventos de webhook aceitos, recusados, deduplicados ou bloqueados pelo limite de taxa com `leapmux automation webhook deliveries <automation>`.

## O que pertence a uma execução e quando ela termina {#what-belongs-to-a-run-and-when-it-ends}

Uma execução em terminal abre uma única aba de terminal. O código de saída 0 indica sucesso. Qualquer outro código de saída indica falha. **Open** mostra a saída do terminal sem rodar o comando de novo. Para repetir o comando, escolha **Run Now**.

Uma execução de agente inclui a aba principal do agente e todas as abas de agente ou de terminal que a execução abre no mesmo Worker, diretamente ou por meio de outra aba filha. Um agente que uma execução abre em outra máquina roda por conta própria e não pertence à execução.

- **Limite de tempo:** **A run stops after** limita por quanto tempo uma execução trabalha. O temporizador pausa enquanto a execução aguarda a sua resposta a uma solicitação de aprovação ou a uma pergunta. Se você pausar manualmente a fila do agente, o temporizador continua rodando.
- **Depois que uma execução termina:** Quando uma execução de agente termina, o programa do agente continua aberto por 10 minutos ou até o limite de tempo da execução, o que ocorrer primeiro. Depois disso, o LeapMux encerra o programa. Você ainda pode ler a conversa, e uma mensagem sua inicia o programa novamente para continuá-la.
- **Alarmes dentro de uma execução:** Se um agente agendar uma etapa futura com o próprio alarme interno ou com uma espera em segundo plano, esse alarme roda dentro do processo do agente e desaparece quando o LeapMux encerra o programa. Em vez disso, use `leapmux agent send <agent> "<message>" --at <time>`: o LeapMux armazena mensagens agendadas na fila e considera uma mensagem agendada pendente como trabalho ativo da execução.
- **Assumir uma execução:** Quando você envia uma mensagem ao agente de uma execução, o LeapMux encerra o limite de tempo da execução, mantém o programa do agente aberto depois que ela termina e a deixa fora da limpeza automática. Depois que uma execução termina, **Failover to Another Agent…** no menu da aba dela tem o mesmo efeito, e a execução continua com o novo agente. Enquanto estiver em execução, essa execução segue as [regras de execuções sobrepostas](#overlapping-runs) abaixo.
- **Reabrir uma aba fechada:** Quando você fecha a aba principal de uma execução de agente, a execução termina. Se você [reabrir a aba](/docs/workspace/tabs/#reopen-a-closed-tab), ela volta a pertencer à mesma execução, e o programa do agente inicia apenas quando você envia uma mensagem. Depois que uma execução termina, o mesmo vale para cada aba de agente que a execução abriu, desde que a aba da própria execução esteja aberta.
- **Mensagens de outro agente:** Uma mensagem que outro agente envia para uma execução encerrada aguarda na fila até você retomá-la, porque somente você pode continuar uma execução encerrada.
- **Fixar uma aba:** Escolher **Pin Tab** em uma aba de execução protege essa execução contra a limpeza automática.

## Execuções sobrepostas {#overlapping-runs}

O que acontece enquanto uma execução já está em andamento depende do que tenta iniciar em seguida e de as execuções compartilharem ou não uma pasta:

| O que tenta iniciar | Mesmo evento ou execução manual | Outro evento ou execução manual, pasta compartilhada | Outro evento ou execução manual, **Create New Worktree** ou **Scratch** |
| --- | --- | --- | --- |
| Verificação | Aguarda até a execução terminar e depois espera 30 minutos | Aguarda e depois roda imediatamente após o término da execução | Continua rodando no próprio intervalo |
| Agendamento de horário | Registra **Skipped** e avança para o próximo horário planejado | Registra **Skipped** e avança para o próximo horário planejado | Inicia a própria execução em paralelo |
| **Run Now** | Recusa iniciar uma segunda execução manual | Recusa iniciar | Inicia uma execução manual em paralelo |
| **Run Now with Text…** (apenas para agentes) | Coloca o seu texto na fila para a execução manual em andamento | Recusa iniciar | Inicia uma execução manual em paralelo |

- **Pastas compartilhadas:** As execuções compartilham uma pasta em todos os modos, exceto **Create New Worktree** e **Scratch** — isso inclui **Use Current State**, **Create New Branch**, **Switch to Branch**, **Use Existing Worktree** e qualquer pasta sem Git. Apenas uma execução roda por vez em uma pasta compartilhada.
- **Execuções concluídas com o programa do agente aberto:** Depois que uma execução termina, ela deixa de bloquear novas execuções, mesmo que o programa do agente ainda esteja aberto. Antes que a próxima execução comece para o mesmo evento ou execução manual, ou para qualquer execução em uma pasta compartilhada, o LeapMux encerra primeiro esse programa aberto.

## Notificações e atenção {#notifications-and-attention}

Em [Abas que precisam de você](/docs/workspace/attention/):

- Uma pergunta, uma solicitação de aprovação, uma execução que falhou e uma execução que atingiu o limite de tempo chegam até você, esteja a automação definida como **Quiet** ou **Tell Me**.
- Uma execução que aguarda a sua resposta aparece em **Tabs That Need You** mesmo quando a aba dela está silenciada.
- Uma execução que falhou aparece na entrada da própria automação, e não na aba da execução. Essa entrada desaparece apenas quando você abre a execução a partir da entrada, descarta a entrada, envia uma mensagem para continuar a execução, fecha a aba da execução ou exclui a automação.
- Três execuções com falha seguidas pausam a automação, e três execuções seguidas sem solução pausam um evento de verificação.
- Três erros de verificação seguidos mostram um alerta em **Tabs That Need You** enquanto a verificação mantém o intervalo. Um erro de **Only if** mostra um alerta imediatamente sem pausar a automação.

## Limpeza de execuções antigas {#cleanup-of-old-runs}

Cada Worker tem uma configuração de retenção que controla quantas execuções concluídas permanecem por automação. Abra o menu **`⋯`** de uma máquina em **Workers** e escolha **Automation Runs…** para selecionar **Keep a number** ou **Keep all**.

Quando a limpeza remove uma execução antiga, ela fecha as abas da execução e remove as pastas que a execução criou, seguindo estas regras:

- **Alterações sem commit e commits exclusivos permanecem:** A limpeza mantém uma worktree quando ela tem arquivos rastreados alterados ou novos, arquivos não rastreados ou commits que nenhum outro branch local, tag ou branch de rastreamento remoto contém. A visualização **Runs** mostra por que a limpeza manteve a pasta.
- **Arquivos ignorados pelo Git são excluídos com a worktree:** A limpeza exclui arquivos ignorados junto com uma worktree limpa sem perguntar, incluindo planos e registros em `.leapmux`. Um clone Git dentro de uma pasta ignorada também é excluído, junto com os commits dele.
- **Branches:** Para **Create New Worktree**, a limpeza exclui o branch da execução quando nenhum commit exclusivo for perdido. Para **Create New Branch**, a limpeza aplica a mesma regra e exclui o branch da execução quando o checkout não estiver mais nele e nenhum commit exclusivo for perdido.
- **Pastas Scratch:** A limpeza exclui uma pasta Scratch criada pela execução, a menos que você tenha assumido a execução, fixado a aba dela ou escolhido **Keep** ao fechar a última aba.
- **Pastas que não pertencem à execução:** A limpeza nunca exclui o checkout principal, uma pasta que um agente apenas selecionou nem uma worktree que um agente criou diretamente com `git worktree add` ou `leapmux worktree create`.

## Confiança em pastas para uma execução {#folder-trust-for-a-run}

Alguns agentes (GitHub Copilot, Hermes, Grok Build e ZCode) perguntam se você confia em cada pasta nova antes de carregar servidores MCP, skills ou hooks do projeto. Como cada execução cria uma nova worktree ou pasta Scratch, o LeapMux nunca para uma execução para fazer essa pergunta:

- Se a pasta da execução for uma worktree de um repositório cuja pasta raiz você já marcou como confiável naquele programa de agente, o LeapMux marca automaticamente a nova worktree como confiável naquele programa.
- Caso contrário — inclusive para pastas **Scratch**, ou quando somente uma subpasta foi marcada como confiável — o LeapMux não marca a nova pasta como confiável. A execução continua sem as partes do projeto que exigem confiança, e a lista de execuções mostra um aviso com a pasta que precisa ser marcada como confiável uma vez em uma aba normal.
- Marcar a worktree de uma execução como confiável adiciona uma entrada à lista de confiança do próprio programa do agente. A limpeza remove essa entrada quando o programa permite removê-la; caso contrário, a entrada permanece na lista de configuração do programa depois.

## Quando um agente altera uma automação {#when-an-agent-changes-an-automation}

Um agente em uma aba pode criar, editar, pausar ou excluir imediatamente qualquer automação nos seus Workers, inclusive automações que você criou.

- Cada alteração feita por um agente aparece em **Tabs That Need You** como **New Automation**, **Changed Automation** ou **Deleted Automation**.
- Clique em **Review…** (ou em **Restore…** quando uma automação excluída teve várias versões) para ver cada campo alterado, inclusive **Changes since version 1** e **Load Earlier Versions** quando um agente editou uma automação muitas vezes.
- Clique em **Restore** — ou rode `leapmux automation restore <automation>` — para restaurar uma versão anterior ou uma automação excluída.
- Clique em **Show Source** para ver o código Markdown de uma instrução.
- **Acknowledge** limpa o alerta e exclui as versões anteriores da alteração. Clique nesse botão para manter o estado atual.

## Páginas relacionadas {#related}

- [Criar uma automação](/docs/automations/create-an-automation/): configure programações, verificações e opções de execução.
- [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/): como a exclusão manual de worktrees se compara à limpeza de automações.
- [Modelo de confiança](/docs/security/trust-model/): o que os agentes podem e não podem fazer com automações.
