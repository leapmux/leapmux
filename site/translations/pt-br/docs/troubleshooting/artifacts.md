---
title: "Resolver problemas de artifacts"
description: "O que fazer quando um agente não consegue publicar um artifact, uma tabela mostra um erro, um link para uma versão não abre ou a pré-visualização de HTML falha."
type: docs
weight: 6
source_blob: f0360ee7bccca88246c985489707a67dc94c05bb
---

Cada título descreve um problema que você vê. Para o uso normal, consulte [Artifacts](/docs/workspace/artifacts/).

## Um agente ou um terminal não consegue publicar um artifact {#an-agent-or-a-terminal-cannot-publish-an-artifact}

O comando `leapmux artifact publish` ou `leapmux artifact revise` falha.

**Causa:** Ocorre uma destas condições:

- O comando roda fora de uma aba do LeapMux ou no terminal Quake.
- O agente roda o comando depois que o turno terminou.
- O sandbox do agente não permite que o comando acesse o LeapMux.
- O arquivo está vazio ou tem mais de 10 MiB.
- O LeapMux não consegue determinar o tipo pelo nome do arquivo.

**Solução:**

1. Na aba em que ocorre a falha, mostre a variável que conecta um comando ao LeapMux:

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   Uma linha vazia significa que o comando não está rodando em uma aba do LeapMux. Rode-o em uma aba de agente ou em uma aba de terminal.

2. Se o turno do agente já terminou, envie uma mensagem pedindo ao agente que publique o arquivo.
3. Se o agente não tiver permissão para usar o socket, permita o comando na solicitação de aprovação dele. Você também pode alterar as configurações do sandbox do agente.
4. Se a mensagem pedir `--kind`, adicione o tipo, como `--kind markdown`. O comando `leapmux artifact publish --help` lista todos os tipos.

## Uma tabela mostra um erro em vez de linhas {#a-table-shows-an-error-instead-of-rows}

Um artifact CSV ou TSV mostra um erro com um número de registro e um número de campo.

**Causa:** A tabela viola uma destas regras:

- A primeira linha é um cabeçalho.
- Cada linha tem o mesmo número de campos que o cabeçalho.
- Um campo que contém um separador, aspas ou uma quebra de linha fica entre aspas.
- A tabela tem no máximo 2.000 linhas, 128 colunas e 20.000 células.

**Solução:** Corrija a linha indicada na mensagem e publique o arquivo novamente. Para ver o arquivo exato, clique em **Download Original**.

## Um link para uma versão não abre {#a-revision-link-does-not-open}

O LeapMux mostra **Cannot open the artifact link**.

**Causa:** Ocorre uma destas condições:

- Você não fez login na conta que criou o link.
- A máquina que contém o artifact está offline.
- O LeapMux excluiu o artifact.

**Solução:**

1. Faça login com a conta que criou o link. Um link não funciona em outra conta.
2. Observe a seção **Workers** da barra lateral esquerda, que lista suas máquinas. Se a máquina estiver offline, inicie o LeapMux nela.
3. Clique em **Retry**.

Se o link continuar falhando, procure o título na seção **Artifacts**. O LeapMux pode excluir um artifact que não está em uso; consulte [Ocultar e excluir](/docs/workspace/artifacts/#hide-and-delete).

## O botão Message não encontra a mensagem {#the-message-button-does-not-find-the-message}

Você clica em **Message** em uma aba de artifact, e a aba informa **The source message is unavailable. The saved version is still here.** (A mensagem de origem não está disponível. A versão salva continua aqui.) Ou o botão não aparece.

**Causa:** A mensagem que publicou o artifact não existe mais. Um artifact que você salvou a partir de um arquivo ou que um terminal publicou nunca teve uma mensagem.

**Solução:** Nada foi perdido. Você pode ler, citar e baixar o artifact.

## Uma pré-visualização de HTML permanece estática ou não roda {#an-html-preview-stays-static-or-does-not-run}

O botão **Run Preview** não aparece ou a pré-visualização é encerrada com uma mensagem.

**Causa:** A página não tem nenhum script ou usa algo que a pré-visualização isolada não aceita. Entre os exemplos estão um canvas, um arquivo externo e um documento muito grande.

**Solução:** Leia a mensagem acima da pré-visualização. Em seguida, clique em **Open in Offline Browser Tab** para ver a página em um navegador real, sem conexão de rede. Para corrigir a página, abra o código dela em **Source**.

## Um PDF não é exibido {#a-pdf-does-not-show}

**Causa:** O PDF tem uma senha. O LeapMux não consegue mostrar um arquivo desse tipo.

**Solução:** Clique em **Download Original** e abra o arquivo no seu dispositivo.

## Um download informa que o arquivo do Git mudou {#a-download-says-that-the-git-file-changed}

Você baixa a versão **HEAD** ou a cópia preparada (staged) de um arquivo HTML, e o LeapMux mostra **The selected Git file changed. Refresh it and try again.** (O arquivo do Git selecionado mudou. Atualize-o e tente novamente.)

**Causa:** Alguém fez commit de uma nova versão ou a preparou (staged) enquanto o arquivo estava aberto.

**Solução:** Clique em **Working**, clique novamente em **HEAD** e inicie o download. Para a cópia preparada, rode `leapmux file open <path> --view-mode staged` novamente.
