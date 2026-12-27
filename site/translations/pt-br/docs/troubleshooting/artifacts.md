---
title: "Resolver problemas de artefatos"
description: "O que fazer quando um agente não consegue publicar um artefato, uma tabela mostra um erro, um link para uma versão não abre ou a pré-visualização de HTML falha."
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

Cada título descreve um problema que você vê. Para o uso normal, consulte [Artefatos](/docs/workspace/artifacts/) e [Grupos de artefatos](/docs/workspace/artifact-groups/).

## Um agente ou um terminal não consegue publicar um artefato {#an-agent-or-a-terminal-cannot-publish-an-artifact}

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

## Um grupo de artefatos é grande demais para ser publicado {#an-artifact-group-is-too-large-to-publish}

O comando `leapmux artifact group publish` ou `leapmux artifact group revise` falha, e a mensagem informa um limite.

**Causa:** Ocorre uma destas condições:

- O grupo tem mais de 200 artefatos, mais de 64 subgrupos ou mais de 8 níveis de pastas.
- Um comando publica mais de 50 MiB, ou o grupo inteiro contém mais de 100 MiB.
- Um arquivo está vazio ou tem mais de 10 MiB.

**Solução:**

1. Deixe de fora os arquivos de que você não precisa, por exemplo, com `--exclude "*.log"`.
2. Se atingir o limite de um comando, publique parte dos arquivos primeiro. Adicione os outros com `leapmux artifact group revise <group> <folder>`.
3. Se o grupo continuar grande demais, publique vários grupos.

## Uma nova versão é recusada porque a origem não está disponível {#a-new-version-is-refused-because-the-source-is-unavailable}

O comando `leapmux artifact revise` falha com **artifact source or revision is unavailable** (a origem ou a versão do artefato não está disponível).

**Causa:** O workspace da aba que publicou esta versão está arquivado. Um comando em outra aba não pode usar essa versão, com ou sem `--fork`. O LeapMux também pode ter excluído o artefato.

**Solução:** Desarquive o workspace e rode o comando novamente. Ou publique o arquivo como um novo artefato com `leapmux artifact publish`.

## Uma tabela mostra um erro em vez de linhas {#a-table-shows-an-error-instead-of-rows}

Um artefato CSV ou TSV mostra um erro com um número de registro e um número de campo.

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
- A máquina que contém o artefato está offline.
- O LeapMux excluiu o artefato.

**Solução:**

1. Faça login com a conta que criou o link. Um link não funciona em outra conta.
2. Observe a seção **Workers** da barra lateral esquerda, que lista suas máquinas. Se a máquina estiver offline, inicie o LeapMux nela.
3. Clique em **Retry**.

Se o link continuar falhando, procure o título na seção **Artifacts**. O LeapMux pode excluir um artefato que não está em uso; consulte [Ocultar e excluir](/docs/workspace/artifacts/#hide-and-delete).

## O botão Message não encontra a mensagem {#the-message-button-does-not-find-the-message}

Você clica em **Message** em uma aba de artefato, e a aba informa **The source message is unavailable. The saved version is still here.** (A mensagem de origem não está disponível. A versão salva continua aqui.) Ou o botão não aparece.

**Causa:** A mensagem que publicou o artefato não existe mais. Um artefato que você salvou a partir de um arquivo ou que um terminal publicou nunca teve uma mensagem.

**Solução:** Nada foi perdido. Você pode ler, citar e baixar o artefato.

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
