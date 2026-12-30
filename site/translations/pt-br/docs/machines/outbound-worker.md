---
title: "Adicionar uma máquina sem acesso SSH"
description: "Rode agentes em uma máquina atrás de um firewall, no Windows ou em um servidor sempre ligado: registre a máquina no seu Hub e inicie o LeapMux nela."
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

Adicione uma máquina que você não consegue acessar com `ssh`, por exemplo, uma estação de trabalho no escritório ou um computador Windows. Você instala o LeapMux na máquina, e a própria máquina se conecta ao seu Hub. Você não abre nenhuma porta nela.

Use este método também para um servidor que precisa continuar acessível quando o seu próprio computador está desligado. Se você consegue acessar a máquina com `ssh`, [adicioná-la por SSH](/docs/machines/ssh-hosts/) exige menos trabalho.

```mermaid
flowchart LR
  You["Seu computador ou celular"]
  Hub["Seu Hub"]
  Machine["A nova máquina"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

Os dois lados se conectam ao Hub, e o Hub retransmite o tráfego criptografado entre eles. A máquina pertence à conta do LeapMux que a adiciona. Nenhum outro usuário pode usá-la, nem mesmo um administrador; por isso, cada pessoa adiciona as próprias máquinas.

## Antes de começar {#before-you-start}

- **Um Hub que a máquina consiga acessar.** É uma destas duas opções:
  - **Um Hub em um servidor,** no qual você tem uma conta. Você pode usar a nova máquina também enquanto o seu próprio computador está desligado. A página [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/) mostra como configurar um Hub.
  - **O LeapMux no seu próprio computador,** no modo Solo. Primeiro, [adicione um endereço de rede](/docs/machines/phone-and-other-devices/) que a nova máquina consiga abrir. Você pode usar a nova máquina somente enquanto o LeapMux está em execução no seu computador.
- **O comando `leapmux`** na nova máquina. Consulte [Instalar o LeapMux](/docs/getting-started/installation/). O script de instalação sugere que você rode `leapmux up`. Não rode esse comando nela, porque ele inicia um segundo LeapMux.
- **O seu agente de programação** na nova máquina, por exemplo, `claude` ou `codex`. Você já fez login nele nessa máquina.
- **Uma conta do sistema operacional que não seja `root`** e que não possa usar `sudo` sem uma senha. Um agente pode fazer tudo o que essa conta pode fazer. A seção [O que um agente pode acessar](/docs/security/trust-model/#what-an-agent-can-reach) mostra como verificar a conta.

Na nova máquina, verifique se o Hub responde. Use o endereço do seu próprio Hub. No Windows, use `curl.exe` em vez de `curl`:

```bash
curl -sI https://hub.example.com/
```

## Adicionar a máquina {#add-the-machine}

{{% steps %}}

### Obter os comandos {#get-the-commands}

No LeapMux, clique em **+** na seção **Workers** da barra lateral esquerda. A caixa de diálogo **Register Worker** é aberta. Digite um **Worker name**, por exemplo, `gpu-box`. Para o Windows, escolha **PowerShell**.

{{< screenshot src="register-worker-dialog" alt="Caixa de diálogo Register Worker com um campo para o nome do Worker, uma escolha entre POSIX e PowerShell, um comando para registrar a máquina, um campo para o código que esse comando exibe e um comando para iniciar o Worker" caption="A caixa de diálogo mostra as três etapas para a nova máquina." >}}

O primeiro comando não contém nenhum segredo, portanto você pode enviá-lo à máquina por qualquer meio.

### Rodar o comando na máquina {#run-the-command-on-the-machine}

Copie o primeiro comando e rode-o na nova máquina. Para o PowerShell, o comando é mais longo. Para os outros shells, ele tem esta forma:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

No modo Solo, verifique o endereço depois de `--hub`. Se ele contiver `127.0.0.1` ou `localhost`, substitua-o pelo endereço de rede do seu computador, por exemplo, `http://192.168.1.20:4327`.

O comando exibe um endereço e um código de seis caracteres e, em seguida, aguarda. Se não conseguir acessar o Hub, ele tentará novamente por até cinco minutos.

### Aprovar o código {#approve-the-code}

Digite o código na caixa de diálogo ou abra o endereço em um navegador em que você já fez login. O LeapMux mostra o endereço IP da máquina e o horário da solicitação. Compare esses dados com os da sua máquina e clique em **Approve**. Antes disso, o LeapMux pode pedir que você [comprove a sua identidade](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

{{< callout type="warning" >}}
Aprove somente um comando que você mesmo rodou. Nunca aprove um código que outra pessoa enviou a você. A máquina se torna um Worker seu e pode acessar os seus workspaces e as suas outras máquinas.
{{< /callout >}}

Em seguida, o comando exibe `Approved by` com o seu nome de usuário e `Worker registered.` Se ele mostrar outro nome de usuário, o Worker agora pertence a essa pessoa. Nesse caso, rode `leapmux daemon worker deregister` na máquina e não inicie o Worker.

O código é válido por {{< duration registration-code-ttl >}}. Quando o Hub pode enviar e-mails e o seu endereço está verificado, ele também envia uma mensagem a você sobre cada novo Worker.

### Iniciar o LeapMux na máquina {#start-leapmux-on-the-machine}

Rode o segundo comando na máquina:

```bash
leapmux daemon worker start
```

O comando faz duas perguntas:

1. **Quando o LeapMux é iniciado:** Pressione `Enter` para aceitar a resposta sugerida. Com ela, em um computador pessoal, o LeapMux é iniciado quando você faz login. Em um servidor Linux sem ambiente gráfico, ele é iniciado com a máquina e continua em execução mesmo quando ninguém fez login. Se você quiser esse comportamento em outra máquina, digite `2`.
2. **Se o serviço deve ser instalado:** Digite `y`. Pressionar apenas `Enter` não altera nada.

Em seguida, no Windows, o comando pede a senha da sua conta. No macOS e no Linux, o `sudo` pode pedir a sua senha se o LeapMux for configurado para iniciar com a máquina.

{{< callout type="warning" >}}
Não coloque `sudo` na frente do comando. Se você fizer isso, o LeapMux e todos os agentes dele vão rodar como `root`.
{{< /callout >}}

### Verificar se a máquina está online {#check-that-it-is-online}

A caixa de diálogo no LeapMux agora mostra “gpu-box is online” (gpu-box está online). Clique em **Close**. A máquina tem um ponto verde em **Workers**.

### Abrir um agente na máquina {#open-an-agent-there}

Inicie um novo agente. No launcher, clique no botão que mostra o nome de uma máquina e escolha a nova máquina no menu **Worker**. Depois, escolha uma pasta nessa máquina, digite uma mensagem e clique em **Send**.

{{% /steps %}}

Após uma falha de rede ou uma reinicialização, a máquina volta a se conectar automaticamente.

Uma nova máquina recebe [os títulos dos seus workspaces e a memória compartilhada](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) de outra das suas máquinas. Mantenha uma das outras online até que **Preferences → Memory** mostre a nova máquina como **Up to date** (atualizada).

## Pela linha de comando {#from-the-command-line}

Você não precisa da caixa de diálogo. Rode os dois comandos das etapas acima na nova máquina e abra o endereço que o primeiro exibe.

Depois, no seu próprio computador, verifique a conexão e inicie um agente. Substitua a pasta por um repositório na nova máquina. Se você tiver mais de um workspace, adicione `--workspace <title>`. No modo Solo, omita o primeiro comando:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

Para preparar muitas máquinas sem aprovar cada uma delas, consulte [Registrar a partir de um script](/docs/self-hosting/managing-workers/#register-from-a-script).

## Se algo der errado {#if-something-goes-wrong}

### Quando o registro falha {#when-registration-fails}

Se o primeiro comando foi interrompido antes de exibir um resultado, por exemplo, após `Ctrl+C` ou uma falha de rede, rode-o novamente. Se o Hub já tiver registrado a máquina, o LeapMux conclui esse registro. Caso contrário, ele mostra um novo código.

| A mensagem diz | Causa | O que fazer |
| --- | --- | --- |
| “no machine waits with this code” (na caixa de diálogo) | O código tem um erro de digitação ou expirou. | Verifique o código ou rode o comando novamente. |
| “A machine at an unknown address asked” (na caixa de diálogo) | O Hub está atrás de um proxy reverso e não consegue ler o endereço da máquina. | Verifique se o horário da solicitação corresponde ao do seu comando e aprove somente um comando que você mesmo rodou. O administrador pode corrigir [os cabeçalhos do proxy](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers). |
| “This LeapMux Hub has no owner yet” | O Hub ainda não tem um administrador ou, no modo Solo, ainda não tem uma senha. Até lá, ele responde somente nos endereços que a mensagem lista. | Execute uma das ações que a mensagem lista e rode o comando novamente. |
| “nobody approved the registration before its code expired” | O código é válido por {{< duration registration-code-ttl >}}. | Rode o comando novamente e aprove o novo código. |
| “registration key invalid or already consumed” | Uma chave de registro, usada somente por scripts, funciona uma única vez e é válida por {{< duration registration-key-ttl >}}. | Crie uma nova chave e rode o comando com ela. |
| “a pending registration for Hub … exists” | Uma tentativa anterior com outro Hub não foi concluída. | Para descartá-la, exclua o arquivo que a mensagem mostra e rode o comando novamente. Para concluí-la, rode o comando com o endereço do outro Hub. |
| “this worker is already registered” | A máquina já tem um registro. | Inicie o LeapMux nela ou [registre-a novamente](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| “this account already has … workers registered” | Você atingiu o limite do seu Hub. | [Remova uma máquina antiga](/docs/machines/workers/#remove-a-machine) ou peça ao administrador que aumente [o limite](/docs/self-hosting/configuration/#limits-for-each-user). |

### Quando a máquina não inicia ou continua offline {#when-the-machine-does-not-start-or-stays-offline}

- **No Linux, o comando de início recusa a inicialização no login:** A inicialização no login precisa de uma sessão gráfica ativa. Rode o comando novamente e escolha `2`.
- **O comando de início informa “the Worker is unregistered”:** Você registrou a máquina com outra conta ou com `sudo`. Consulte [O Worker não está registrado](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered).
- **A máquina continua offline:** Rode `leapmux daemon worker status` nela e siga [as verificações para uma máquina offline](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).

## Páginas relacionadas {#related}

- [Suas máquinas (Workers)](/docs/machines/workers/): o estado de cada máquina e como pará-la, reiniciá-la ou removê-la.
- [Gerenciar Workers](/docs/self-hosting/managing-workers/): os arquivos na máquina e como movê-la para outro Hub.
- [Rodar como serviço](/docs/self-hosting/services/): inicialização, status e logs na máquina.
- [Acessar um serviço em outra máquina](/docs/machines/tunnels/): abra um banco de dados ou um servidor de desenvolvimento desta máquina.
