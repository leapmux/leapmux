---
title: "Adicionar uma máquina por SSH"
description: "Rode agentes e terminais em uma máquina Linux ou Mac que você acessa com ssh. O LeapMux copia a si mesmo para ela; não é preciso instalar nada nela antes."
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

Conecte uma máquina que você consegue acessar com `ssh` e rode agentes e terminais nela. Você não precisa instalar o LeapMux nela antes, porque o LeapMux copia a si mesmo para a máquina.

O LeapMux usa o comando `ssh`, o arquivo `~/.ssh/config` e as chaves SSH do seu próprio computador. Assim, os agentes, os terminais, os arquivos e as worktrees do Git funcionam na máquina como no seu próprio computador. Os agentes continuam em execução nela enquanto o seu computador está suspenso.

{{< video-clip src="remote-workers-ssh" alt="Demonstração animada que mostra um Worker já existente, com conexão de saída, na barra lateral, a abertura de Connect SSH Host, a seleção de uma máquina Linux da configuração de SSH, a verificação da impressão digital SHA-256 dela, o envio e a inicialização de um Worker nela pelo LeapMux e a abertura de um terminal nela que roda uname e git status" caption="Você seleciona uma máquina da sua configuração de SSH, verifica a chave dela e abre um terminal nela." >}}

## Antes de começar {#before-you-start}

- O LeapMux está em execução no seu computador, como LeapMux Desktop no modo Solo ou com `leapmux up`. Para outro tipo de instalação, consulte [Escolher a máquina que roda o ssh](#choose-the-machine-that-runs-ssh).
- `ssh <machine>` funciona em um terminal do seu computador. Um host de salto no seu `~/.ssh/config` também funciona.
- A máquina roda Linux (`amd64` ou `arm64`) ou macOS em Apple Silicon. Para o Windows ou para uma máquina que você não consegue acessar com `ssh`, consulte [Adicionar uma máquina sem acesso SSH](/docs/machines/outbound-worker/).
- O seu agente de programação, por exemplo, `claude` ou `codex`, está instalado na máquina, e você já fez login nele nessa máquina.

## Conectar a máquina {#connect-the-machine}

{{% steps %}}

### Abrir o formulário {#open-the-form}

Na seção **Workers** da barra lateral esquerda, clique em `>_` (**Connect SSH Host**).

### Escolher a máquina {#choose-the-machine}

Clique em um nome em **From ~/.ssh/config**. Se a máquina não estiver na lista, digite-a em **SSH host**, por exemplo, `gpu-box`, `alice@10.0.0.42` ou `alice@10.0.0.42:2222`.

### Testar a conexão {#test-the-connection}

Clique em **Test Connection**. O LeapMux mostra o sistema operacional da máquina e os agentes de programação que encontrou.

{{< screenshot src="ssh-host-dialog" alt="Caixa de diálogo Connect SSH Host com duas máquinas da configuração de SSH, a máquina ml-train selecionada e um resultado de teste verde com linux amd64 e os agentes detectados agy, claude e codex" caption="O teste mostra o sistema operacional e os agentes que o LeapMux encontrou." >}}

### Verificar a chave da máquina {#check-the-key-of-the-machine}

Se o seu computador nunca se conectou a essa máquina, a caixa de diálogo **Verify SSH Host Key** é aberta. Compare a impressão digital com a que foi fornecida pelo administrador do seu servidor ou pelo console da sua nuvem. Se elas forem iguais, clique em **Trust & Test**. Se forem diferentes, clique em **Cancel**, porque outro servidor pode estar respondendo no lugar do seu. Quando você confia em uma chave, o LeapMux a adiciona ao arquivo `known_hosts` do seu computador.

### Conectar {#connect}

Clique em **Save & Connect**. Primeiro, o LeapMux pode pedir que você [comprove a sua identidade](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Em seguida, ele copia o próprio programa para a máquina e o inicia. A máquina aparece em **Workers** com um ponto verde e um selo **SSH**.

### Abrir um agente na máquina {#open-an-agent-there}

Inicie um novo agente ou terminal. No launcher, clique no botão que mostra o nome de uma máquina e escolha a nova máquina no menu **Worker**. Depois, escolha uma pasta nessa máquina.

{{% /steps %}}

**Save** salva a máquina sem conectá-la. Nesse caso, ela aparece em **Workers**, onde um clique a conecta.

## Senhas, frases secretas e chaves de segurança {#passwords-passphrases-and-security-keys}

Quando o SSH precisa de uma senha, de uma frase secreta, de um código de uso único ou de um toque em uma chave de segurança, o LeapMux Desktop pede isso a você. Esse recurso precisa do OpenSSH 8.5 ou posterior no seu computador. Você escolhe por quanto tempo o LeapMux mantém uma senha ou uma frase secreta:

- **Use once:** O LeapMux a esquece imediatamente.
- **Until LeapMux quits** para uma frase secreta ou **This session** para uma senha: O LeapMux a mantém na memória. Por padrão, o LeapMux a esquece após 12 horas ou após 4 horas sem uso.
- **O repositório de senhas do seu sistema operacional**, por exemplo, as Chaves do macOS (Keychain): O LeapMux a mantém até que você a exclua. Para excluir uma senha, escolha **Forget Saved Password** no menu da máquina. Isso não exclui uma frase secreta salva. Para excluir uma frase secreta, abra o repositório de senhas e remova a entrada de `LeapMux SSH Credentials` cuja conta começa com `key-v1`.

O LeapMux nunca oferece a opção de salvar um código de uso único ou um PIN. Para alterar os dois prazos ou desativar as perguntas, abra [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked).

Com `leapmux up` e com o comando `leapmux`, o LeapMux nunca faz essas perguntas. Nesse caso, você precisa de uma chave que funcione sem interação, por exemplo, por meio do `ssh-agent`. Este comando deve ser bem-sucedido no computador que roda o `ssh`:

```bash
ssh -o BatchMode=yes <machine> true
```

O LeapMux também usa o agente SSH do seu sistema ou do seu gerenciador de senhas. A página [Modelo de confiança](/docs/security/trust-model/) explica como o LeapMux protege esses segredos.

## Reconectar {#reconnect}

Após uma suspensão ou uma falha de rede, o LeapMux volta a se conectar automaticamente. Ele espera mais tempo após cada falha, mas nunca muito mais que um minuto. Para tentar imediatamente, clique em **Retry Now** ou **Reconnect** abaixo do nome da máquina.

- **Sign-in required:** Uma tentativa automática nunca pede uma senha. Clique em **Sign In**.
- **A máquina foi reiniciada:** O LeapMux se conecta novamente e inicia o próprio programa nessa máquina. Os agentes são iniciados novamente e mantêm as conversas, mas [um turno que a reinicialização interrompeu não continua](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). Se a máquina ainda tiver um ponto verde, mas não responder, escolha **Reconnect SSH** no menu dela.
- **O LeapMux foi reiniciado no seu computador:** Clique em **Reconnect**. Para conectar a máquina a cada inicialização do LeapMux, ative **Auto-connect when LeapMux starts** nas [opções avançadas](/docs/machines/ssh-options/#advanced-options) dela.

## Desconectar, parar ou remover {#disconnect-stop-or-remove}

Escolha a ação no menu da máquina:

| Ação | Agentes e terminais na máquina | A máquina no LeapMux |
| --- | --- | --- |
| **Disconnect SSH** | Continuam em execução | Permanece, mas fica offline. Com o [transporte **Direct**](/docs/machines/ssh-options/#transport), ela continua online. |
| **Restart Worker…** | São encerrados, e os agentes são iniciados novamente | Permanece |
| **Stop Worker…** | São encerrados | Permanece. O LeapMux se conecta novamente somente quando você solicita a conexão. |
| **Remove SSH Host…** | São encerrados | É removida |

{{< callout type="warning" >}}
**Remove SSH Host…** encerra os agentes e terminais em uma máquina conectada. Para mantê-los, desmarque **Deregister linked LeapMux Worker** na caixa de diálogo. Se a máquina não estiver conectada, os agentes dela continuam em execução onde você não pode vê-los. Selecione **Stop remote Worker daemon** para encerrá-los.

Se esta for a sua única máquina, ao removê-la você também perderá [os títulos dos seus workspaces e a memória compartilhada](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).
{{< /callout >}}

## Atualizar o LeapMux na máquina {#update-leapmux-on-the-machine}

O LeapMux mostra **Update available** quando pode instalar uma versão mais recente na máquina. A atualização encerra os agentes e shells na máquina, e os agentes são iniciados novamente depois.

1. Clique em **Update** abaixo do nome da máquina.
2. Mantenha **Refresh remote LeapMux binary before restarting** selecionado.
3. Compare as versões e clique em **Update & Restart**. Quando há trabalho em andamento, o botão mostra **Stop Work, Update and Restart**.

Se o botão mostrar **Downgrade & Restart**, clicar nele instala uma versão mais antiga do que a atual da máquina. Em alguns builds de desenvolvimento, o LeapMux não consegue determinar qual versão é mais antiga. Nesse caso, a caixa de diálogo avisa você.

## Escolher a máquina que roda o `ssh` {#choose-the-machine-that-runs-ssh}

Um navegador não pode rodar o `ssh`, e o Hub nunca faz isso. Um Worker roda esse comando para você. O LeapMux chama esse Worker de gateway SSH. O gateway precisa das chaves SSH e deve estar online enquanto você usa a máquina remota.

| Como você usa o LeapMux | O que roda o `ssh` |
| --- | --- |
| LeapMux Desktop no modo Solo ou `leapmux up` | O seu computador. Você não precisa fazer nada. |
| LeapMux Desktop, conectado a um Hub em outra máquina | O seu computador, depois que você clica em **Run Local Worker on This Device** em **Connect SSH Host** |
| Um navegador, conectado a um Hub em outra máquina | [Outro Worker](/docs/machines/outbound-worker/) que tenha as suas chaves SSH |

Se vários Workers puderem rodar o `ssh`, escolha um em **Connect via Worker**. Nesse caso, a lista **Workers** mostra `via <gateway>` abaixo de cada máquina SSH.

Se você não tiver nenhum outro Worker, use o comando `leapmux` no seu computador. A máquina permanece conectada até que você pressione `Ctrl+C`:

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## Pela linha de comando {#from-the-command-line}

Estes comandos fazem o mesmo trabalho. Rode-os em um terminal fora do LeapMux. Em uma aba no LeapMux, somente `leapmux ssh list` e `leapmux ssh get` funcionam.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

Para rodar um único comando na máquina, adicione `--ssh <host>` a ele. Consulte [Rodar comandos em outra máquina](/docs/cli/remote-commands/).

## Se algo der errado {#if-something-goes-wrong}

### SSH host key changed (a chave de host SSH mudou) {#ssh-host-key-changed}

A máquina apresenta uma chave diferente da anterior. Alguém reconstruiu o servidor, ou outro servidor responde no lugar dele. O LeapMux recusa a conexão, e nenhum botão permite ignorar essa verificação.

1. Compare a impressão digital em **Presented** com a que foi fornecida pelo administrador do seu servidor ou pelo console da sua nuvem.
2. Se elas forem iguais, rode o comando `ssh-keygen -R` da caixa de diálogo no computador que roda o `ssh`.
3. Conecte-se novamente e verifique a nova chave.

### O botão para confiar na chave está desativado {#the-button-to-trust-the-key-is-disabled}

O botão mostra **Trust & Test** ou **Trust & Connect**. Ele fica desativado quando a chave do host de salto é desconhecida, porque o LeapMux pode adicionar somente a chave da última máquina. Rode `ssh <jump-host>` uma vez em um terminal do computador que roda o `ssh` e aceite a chave nele.

### A máquina não consegue rodar o programa {#the-machine-cannot-run-the-program}

Algumas máquinas bloqueiam programas no diretório pessoal com a opção de montagem `noexec`. Escolha outra pasta em **Remote dir** nas [opções avançadas](/docs/machines/ssh-options/#advanced-options). Você também pode instalar o `leapmux` na máquina por conta própria e escolher **Existing** como a [origem do binário](/docs/machines/ssh-options/#binary-source) antes da primeira conexão.

### Reset SSH Worker registration? (redefinir o registro do Worker SSH) {#reset-ssh-worker-registration}

O LeapMux acessou a máquina, mas o Hub não a reconhece mais. Isso acontece, por exemplo, depois da restauração do Hub a partir de um backup antigo.

Uma redefinição encerra os agentes e shells na máquina, exclui o registro antigo dela e a registra novamente. Primeiro, verifique se a caixa de diálogo mostra a máquina correta e se você usa o Hub correto. Depois, clique em **Reset Registration** e confirme. Se você não tiver certeza, clique em **Cancel**.

Para outros erros, consulte [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/).

## Páginas relacionadas {#related}

- [Opções de SSH e chaves de host](/docs/machines/ssh-options/): outra porta, chave ou pasta e o modo como a máquina acessa o LeapMux.
- [Suas máquinas (Workers)](/docs/machines/workers/): o que significam os pontos e o menu de uma máquina.
- [Acessar um serviço em outra máquina](/docs/machines/tunnels/): abra um banco de dados ou um servidor de desenvolvimento desta máquina.
- [Comandos para SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): todas as opções de `leapmux ssh`.
