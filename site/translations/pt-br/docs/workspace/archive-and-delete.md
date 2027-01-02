---
title: "Arquivar ou excluir um workspace"
description: "Arquive um workspace para manter os históricos das conversas ou exclua-o. Veja o que fica no disco, o que acontece com a memória e como trazê-lo de volta."
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

Quando o trabalho de um workspace estiver concluído, arquive-o ou exclua-o. Esta página compara o arquivamento com a exclusão e mostra o que é mantido em cada caso.

## Arquivar ou excluir {#archive-or-delete}

Arquive um workspace quando quiser manter os históricos das conversas dele. Exclua-o quando não precisar deles.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes e terminais em execução | São encerrados | São encerrados |
| Abas, históricos das conversas e layout | São mantidos, somente leitura | São perdidos |
| [Chats paralelos](/docs/agents/side-chats/#find-a-side-chat-again) | São mantidos | São mantidos por 30 dias após a última pergunta. Exclua-os em **All**, na aba **Side Chats**. |
| Entradas na [memória compartilhada](/docs/workspace/shared-memory/) | São mantidas, mas nenhum agente as recebe | Você escolhe |
| Arquivos, branches e worktrees | Permanecem no disco | Permanecem no disco, exceto uma pasta Scratch que você opte por excluir |
| Como reverter | **Unarchive** | Não é possível |

{{< callout type="warning" >}}
Não é possível desfazer a exclusão de um workspace.
{{< /callout >}}

1. Abra o menu **`⋯`** do workspace.
2. Escolha **Archive** ou **Delete**.
3. Confirme na caixa de diálogo.

Você também pode arrastar o workspace para a seção **Archived**. Isso abre a mesma caixa de diálogo.

Se uma máquina estiver offline nesse momento, os agentes e os terminais dela são encerrados quando ela se conecta novamente.

## Continuar um workspace arquivado {#continue-an-archived-workspace}

Um workspace arquivado é movido para a seção **Archived**. Você pode ler os históricos das conversas dele, mas não pode enviar uma mensagem, abrir uma aba nem mudar de branch.

Para continuar o trabalho, escolha **Unarchive** no menu do workspace. O LeapMux inicia os agentes dele novamente e retoma as filas deles, exceto os agentes de [execuções de automação](/docs/automations/runs/) encerradas, que permanecem parados. No caso de um workspace de automação, desarquivar encerra apenas a pausa causada pelo arquivamento; qualquer outra pausa continua valendo. O turno que o arquivamento interrompeu não continua, portanto peça ao agente que prossiga. Para iniciar um novo shell em um terminal, pressione `Enter` nele.

O menu **`⋯`** ao lado de **Archived** tem mais dois comandos. **Unarchive All** desarquiva todos os workspaces arquivados. **Empty Archive…** exclui todos os workspaces arquivados, exclui qualquer automação pertencente a um workspace arquivado e move as entradas deles na memória compartilhada para **Deleted**. Excluir um único workspace de automação também exclui a automação dele e encerra a programação e as verificações dela.

## Decidir o que é excluído com o workspace {#decide-what-a-deletion-takes-with-it}

A caixa de diálogo de exclusão pergunta sobre duas coisas, quando o workspace as tem:

- **As entradas dele na memória compartilhada.** Mova-as para um repositório do workspace ou exclua-as. As entradas excluídas permanecem em **Deleted**, na memória, por {{< duration account-store-retention >}}. As instruções do workspace deixam de existir junto com ele.
- **A [pasta Scratch](/docs/agents/start-an-agent/#work-without-a-project) dele.** Uma caixa de seleção exclui também a pasta. Essa opção exclui todos os arquivos da pasta, e não é possível desfazer a exclusão. A exclusão também encerra todos os [chats paralelos](/docs/agents/side-chats/) que ainda estão respondendo na pasta. A caixa de seleção não aparece enquanto a máquina está offline.

Um workspace excluído deixa as worktrees dele no disco. Para removê-las, consulte [Limpar worktrees antigas](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees).

## Usar a linha de comando {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` também exclui as entradas do workspace. Para manter algumas delas, mova-as antes com `leapmux memory move <entry> --to repository`.

## Páginas relacionadas {#related}

- [Workspaces](/docs/workspace/workspaces/): crie um workspace e encontre-o na barra lateral.
- [O que para e o que continua em execução](/docs/machines/keep-agents-running/): os outros eventos que encerram um agente.
- [Fechar e excluir worktrees](/docs/workspace/close-and-delete-worktrees/): remova os arquivos de trabalhos antigos.
