---
title: "Suas máquinas (Workers)"
description: "Entenda a lista Workers: veja qual máquina está online, reconecte, pare, reinicie ou atualize uma máquina e verifique uma máquina cuja chave mudou."
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

Esta página explica a seção **Workers** da barra lateral esquerda. Ela mostra as máquinas que rodam seus agentes, e é nela que você controla cada máquina.

Um Worker é a parte do LeapMux que roda em uma máquina e inicia nela os agentes, os terminais e as abas de navegador. No modo Solo, o LeapMux inicia automaticamente um Worker no seu próprio computador. Cada máquina que você adiciona recebe a própria linha.

## Entender a lista {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="Seção Workers com quatro máquinas: ml-train com um ícone azul de CPU e um selo SSH, gpu-devbox com um ícone laranja do Linux, Local com um ícone verde-petróleo do macOS (cada uma com um ponto verde), e staging-box com um ponto âmbar, o texto Unknown host key e o botão Verify Key" caption="Cada linha é uma máquina. O ícone colorido a identifica em todo o aplicativo, e o ponto mostra o estado dela." >}}

- **Ponto verde:** A máquina está online.
- **Ponto vermelho:** A máquina está offline. As abas dela mostram o último conteúdo, e não é possível usá-las.
- **Ponto âmbar:** A máquina precisa da sua atenção. A linha abaixo do nome informa o motivo.
- **Selo SSH:** O LeapMux se conecta a essa máquina [por SSH](/docs/machines/ssh-hosts/).

Cada máquina recebe um ícone correspondente ao sistema operacional (Linux, macOS ou Windows) e uma cor da paleta do tema ativo quando é registrada ou iniciada pela primeira vez. Quando você tem mais de uma máquina, o LeapMux exibe o ícone colorido da máquina nos checkouts, nas pastas e nas abas para que você saiba a qual máquina pertence cada item. Na linha de um workspace com um único local, o ícone aparece antes do título. As abas dentro de um checkout ou de uma pasta omitem o ícone repetido da máquina, a menos que uma aba filha rode em outra máquina.

Clique em uma linha para ver os [túneis](/docs/machines/tunnels/) para essa máquina. Abra o menu `⋯` dela, ou clique na linha com o botão direito, para ver a versão, o sistema operacional e todas as ações — incluindo **Check Agents…** (que abre **Preferences → Agents** com essa máquina expandida) e **Automation Runs…** (que define quantas [execuções de automação](/docs/automations/runs/#cleanup-of-old-runs) concluídas permanecem nessa máquina). Clique duas vezes no nome para alterá-lo.

### Alterar o ícone e a cor de uma máquina {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="Caixa de diálogo Customize Worker para gpu-devbox mostrando uma pré-visualização em tempo real com uma linha de checkout de exemplo, treze amostras de cor do tema com o laranja selecionado, um botão Random, abas de categoria de ícones, um campo de pesquisa e uma grade de ícones" caption="Escolha uma cor do tema e um ícone para uma máquina." >}}

1. Clique no ícone da máquina em **Workers**, ou abra o menu `⋯` dela e escolha **Change Icon & Color…**.
2. Escolha uma cor da paleta do tema ou clique em **Random** para obter outra cor.
3. Escolha um ícone e clique em **Save**. A categoria **OS & Devices** inclui distribuições Linux como Ubuntu, Debian e Fedora. A categoria **Server & Cloud** inclui plataformas como Docker e Kubernetes. O campo de pesquisa permite buscar ícones em todas as categorias, inclusive na coleção completa do Lucide.

A escolha fica salva na máquina e se adapta automaticamente quando você muda de tema. Você também pode passar `--icon` e `--icon-color` para `leapmux daemon worker register`. Por exemplo, use `--icon os:ubuntu`, `--icon platform:docker` ou `--icon lucide:rocket`.

Quando você inicia um agente, um terminal ou uma aba de navegador, você seleciona a máquina no menu **Worker** do launcher.

## Adicionar uma máquina {#add-a-machine}

| A sua situação | O que fazer |
| --- | --- |
| Você consegue acessar a máquina com `ssh` | Clique em `>_` no cabeçalho da seção. Consulte [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/). |
| Você não consegue acessá-la com `ssh`, ela roda Windows ou precisa continuar acessível quando o seu computador está desligado | Clique em **+** no cabeçalho da seção. Consulte [Adicionar uma máquina sem acesso SSH](/docs/machines/outbound-worker/). |
| É este computador, e o LeapMux Desktop está conectado a um Hub em outra máquina | Ative **Preferences → Desktop → Run local Worker on this device** |

O Worker local da última linha roda enquanto o LeapMux Desktop está aberto e você está com o login ativo. Os agentes dele são encerrados quando você faz logout, escolhe **Switch Mode…** ou encerra o aplicativo.

## Quando uma máquina está offline {#when-a-machine-is-offline}

Um Worker volta a se conectar automaticamente. Ele espera mais tempo após cada falha, mas nunca mais que cerca de quatro minutos. Não reinicie o Worker para acelerar isso, porque uma reinicialização encerra os agentes e shells dele.

A linha abaixo do nome informa qual é o problema:

| Texto | Significado | Botão |
| --- | --- | --- |
| **Worker offline** | A máquina não tem conexão com o Hub | **Refresh Status** lê o estado novamente |
| **Connection interrupted** | A máquina está online, mas esta janela perdeu a conexão com ela | **Retry Connection** faz a conexão agora |
| **Reconnecting…** | O Worker local deste computador aguarda a próxima tentativa | **Reconnect** faz a conexão agora |
| **Local Worker failed** | O Worker local deste computador não foi iniciado | **Retry Local Worker** o inicia novamente |
| **SSH disconnected** ou **Sign-in required** | O LeapMux perdeu a conexão SSH | Consulte [Reconectar](/docs/machines/ssh-hosts/#reconnect) |
| **Unknown host key** | O computador que roda o `ssh` não conhece a chave desta máquina SSH | **Verify Key** mostra a chave, para que você possa [compará-la](/docs/machines/ssh-hosts/#check-the-key-of-the-machine) |
| **Host key changed** | A máquina SSH apresenta uma chave diferente da anterior | **Verify Key** mostra a nova chave e [as etapas](/docs/machines/ssh-hosts/#ssh-host-key-changed) |

Se a linha informar que um gateway está offline, inicie a máquina que a linha indica. Essa máquina faz a [conexão SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) com esta.

Se uma máquina continuar offline, verifique se ela está ligada, se não está suspensa e se está conectada à rede. Depois, rode `leapmux daemon worker status` nela. Para outras causas, consulte [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/).

## Parar ou reiniciar uma máquina {#stop-or-restart-a-machine}

Tanto uma parada quanto uma reinicialização encerram todos os agentes, shells, abas de navegador e túneis dessa máquina, em todos os workspaces. A máquina continua registrada, e o LeapMux mantém as conversas e a última tela de cada terminal. Se essa máquina conecta outras máquinas por SSH, essas conexões também são encerradas, mas os agentes dessas outras máquinas continuam em execução.

1. Abra o menu da máquina e escolha **Restart Worker…** ou **Stop Worker…**.
2. Abra **View Affected Tabs** e verifique se nada importante está em execução.
3. Clique em **Restart Worker** ou **Stop Worker**. Quando há trabalho em andamento, o botão de reinicialização mostra **Stop Work and Restart**. Se você esperar mais de 60 segundos, clique primeiro em **Check Again**, porque a lista pode estar desatualizada.

Após uma reinicialização, os agentes voltam a ser iniciados automaticamente e mantêm as conversas. Um turno que a reinicialização interrompeu não continua. Consulte [O que reaparece depois de uma parada](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop).

Após uma parada, a forma de iniciar novamente depende de como o Worker roda:

| Como o Worker roda | Como iniciá-lo novamente |
| --- | --- |
| Serviço em segundo plano | Rode `leapmux daemon worker start` na máquina. Ele também é iniciado no próximo login ou na próxima inicialização do sistema. |
| Por SSH | Escolha **Connect SSH** ou **Reconnect SSH** no menu da máquina |
| Worker local do LeapMux Desktop | Ative **Run local Worker on this device** novamente |
| Em um terminal com `leapmux daemon worker run` | Rode o comando novamente |

O LeapMux desativa uma ação que não funciona para uma máquina:

- **O seu próprio computador no modo Solo:** O Worker faz parte do próprio LeapMux. Encerre e abra o LeapMux Desktop ou rode `leapmux daemon solo restart`.
- **Worker local do LeapMux Desktop:** Você pode pará-lo somente nesse computador. Reinicie o aplicativo para reiniciá-lo.
- **Contêiner:** Você pode reiniciar o Worker, mas somente a sua ferramenta de contêineres pode pará-lo.
- **Uma máquina que está offline ou um Worker que roda com privilégios de administrador:** Use os comandos na própria máquina.

Se a caixa de diálogo mostrar **Restart unconfirmed** ou **Stop unconfirmed**, o LeapMux perdeu a conexão antes de ver o resultado. Verifique a máquina antes de tentar novamente.

**Restart Hermes Gateway…** no mesmo menu controla um serviço diferente. Consulte [Reiniciar o gateway do Hermes](/docs/agents/hermes-gateway/).

## Quando uma máquina tem outra versão {#when-a-machine-has-another-version}

É recomendável que uma máquina rode a mesma versão do LeapMux que o Hub. Com outra versão, algumas abas não podem ser abertas novamente. A linha abaixo do nome mostra um destes textos:

- **Update available:** O LeapMux pode atualizar essa máquina SSH para você. Clique em **Update**. Consulte [Atualizar o LeapMux na máquina](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine).
- **Newer than Hub** ou **Build mismatch:** Clique em **Details** para comparar as versões e copiar o comando.

No caso de um serviço em segundo plano, instale a versão do Hub na máquina e reinicie o Worker nela. Isso encerra os agentes e shells dele. A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) mostra o passo a passo, inclusive para um contêiner.

## Quando a chave de uma máquina muda {#when-the-key-of-a-machine-changed}

Cada Worker tem uma chave que prova a identidade dele. O LeapMux memoriza a chave na primeira conexão. Se a chave for diferente mais tarde, o LeapMux não envia nada à máquina e abre a caixa de diálogo **Worker public key changed**.

Isso é raro. Um Worker mantém a própria chave, e uma máquina que você registra novamente conta como uma nova máquina, sem esse aviso. Uma chave diferente pode significar que outro programa está se passando pela sua máquina. Verifique a chave antes de aceitá-la.

{{< screenshot src="worker-key-mismatch" alt="Caixa de diálogo Worker public key changed com o valor SHA-256 e a chave pública completa, tanto os esperados quanto os anunciados, e os botões Reject e Accept" caption="Compare o valor Announced com o valor na própria máquina." >}}

1. Copie o valor **SHA-256** em **Announced** e clique em **Reject**.
2. Abra um shell na máquina sem usar o LeapMux, por exemplo, com `ssh`.
3. Mostre o estado do Worker:

   ```bash
   leapmux daemon worker status
   ```

4. Compare a linha `Key SHA-256` com o valor que você copiou.
5. Se os valores forem iguais, abra o menu da máquina em **Workers** e escolha **Verify Worker Key…**. Na caixa de diálogo, clique em **Accept** e clique novamente para confirmar.
6. Se os valores forem diferentes, não aceite a chave. Avise a pessoa que administra o Hub.

O comando da etapa 3 é diferente para estas máquinas:

- **Um computador com o LeapMux Desktop no modo Solo ou com `leapmux up`:** `leapmux daemon solo status`
- **Um Worker em um contêiner:** `docker exec <container> leapmux daemon worker status`
- **Uma máquina à qual o LeapMux se conecta por SSH:** O valor é `key_sha256` na última linha desta saída:

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### Quando um comando recusa a chave {#when-a-command-refuses-the-key}

O comando `leapmux` memoriza as chaves separadamente do aplicativo. Quando recusa uma chave, ele exibe o novo valor depois de `presented`. Compare esse valor da mesma maneira. Se ele estiver correto, remova a chave antiga no computador em que o comando falhou:

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

Se o comando usou `--hub`, passe o mesmo `--hub` aqui. A próxima conexão salva a nova chave.

Um Worker também memoriza as chaves dos seus outros Workers. Ele precisa delas para enviar as alterações dos títulos dos seus workspaces e da memória compartilhada, e também para um túnel que começa em uma aba. Enquanto uma chave é diferente da que foi salva, a outra máquina não recebe nenhuma alteração, e **Preferences → Memory** informa isso. Depois de verificar a nova chave, remova a chave salva na máquina que recusa a nova:

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

Para ver o valor SHA-256 de cada chave em que este aplicativo ou navegador confia, abra **Preferences → Advanced → Trusted Worker keys**.

## Remover uma máquina {#remove-a-machine}

**Deregister…** no menu encerra tudo o que está em execução na máquina e a remove do LeapMux. Para uma máquina SSH, o menu mostra, no lugar dessa opção, [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove). Para usar a máquina novamente, adicione-a de novo. A página [Gerenciar Workers](/docs/self-hosting/managing-workers/#remove-a-worker) explica o que permanece no disco dela.

Se esta for a sua única máquina, você também perderá [os títulos dos seus workspaces e a memória compartilhada](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). Nesse caso, a caixa de diálogo pede que você aceite essa perda.

## Páginas relacionadas {#related}

- [O que para e o que continua em execução](/docs/machines/keep-agents-running/): o que cada ação faz com seus agentes.
- [Acessar um serviço em outra máquina](/docs/machines/tunnels/): os túneis desta lista.
- [Modelo de confiança](/docs/security/trust-model/): por que o LeapMux memoriza chaves e o que um Hub pode ver.
