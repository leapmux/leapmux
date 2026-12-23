---
title: "Resolver problemas de serviços e contêineres"
description: "Corrija um serviço ou contêiner do LeapMux que não inicia, não volta após o computador reiniciar ou está inacessível: encontre a mensagem e siga as etapas."
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

Esta página ajuda quando o LeapMux roda como serviço em segundo plano ou em um contêiner e não inicia, não para ou não pode ser acessado. Para o aplicativo no seu computador, consulte [Resolver problemas do LeapMux Desktop](/docs/troubleshooting/desktop-app/).

## Ler primeiro o motivo {#read-the-reason-first}

Rode este comando na máquina do serviço, com a conta que roda o LeapMux. Para outro [modo](/docs/self-hosting/run-modes/), substitua `hub` por `solo`, `worker` ou `dev`:

```bash
leapmux daemon hub status
```

Após uma falha, a primeira linha é `Hub: Failed`, e `Reason:` mostra a mensagem. Procure essa mensagem abaixo. Se você iniciou o LeapMux com `--config` ou `--data-dir`, adicione a mesma opção aqui. Sem ela, o comando consulta outra instância.

No caso de um contêiner, leia o log dele:

```bash
docker logs <container>
```

## Um serviço não inicia {#a-service-does-not-start}

### “Startup wait expired” {#startup-wait-expired}

O LeapMux não ficou pronto em um minuto. Ele ainda pode continuar a inicialização, por exemplo, enquanto atualiza um banco de dados grande.

1. Rode `leapmux daemon hub status` até que ele mostre `ready` ou uma falha.
2. Se a máquina for sempre lenta assim, aguarde mais tempo na próxima vez: `leapmux daemon hub start --timeout 5m`.

### “login startup requires an active desktop session” ou “Failed to connect to bus” {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Você escolheu a inicialização no login em uma máquina Linux, e a sua conta não tem uma sessão gráfica de desktop nela. Um login por SSH não conta. Use a inicialização com o sistema, que também funciona quando ninguém fez login:

```bash
leapmux daemon hub start --startup=boot
```

Se a conta tiver uma sessão de desktop, “Failed to connect to bus” aparece em um shell aberto com `sudo` ou `su`. Faça login diretamente na conta, por exemplo, com `ssh`, e rode o comando novamente.

### “noninteractive setup requires” ou “interactive prompts are disabled” {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

A primeira inicialização faz duas perguntas. Um script, um job de CI ou um agente de programação não consegue respondê-las. Informe as respostas no comando:

```bash
leapmux daemon worker start --startup=boot --yes
```

No macOS e no Linux, a inicialização com o sistema também precisa do `sudo`. Um script pode usá-la somente quando o `sudo` não pede nenhuma senha. Não permita o `sudo` sem senha para a conta de um Worker, porque, com isso, todos os agentes poderiam se tornar `root`. Rode o comando com `ssh -t` e digite a senha.

### “address already in use” {#address-already-in-use}

Outro programa já está usando a porta 4327. Muitas vezes, é uma instância do LeapMux que já está em execução.

1. Encontre o programa:
   - macOS e Linux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. Se for o LeapMux em outro modo, pare a instância de que você não precisa, por exemplo, com `leapmux down`. O serviço dela inicia novamente no próximo login ou na próxima inicialização do computador. Para evitar isso, rode também `leapmux daemon solo disable`.
3. Se você precisar dos dois programas, defina outra porta para o LeapMux no [arquivo de configuração](/docs/self-hosting/configuration/) dele. Mantenha o endereço antes da porta. Sem ele, o LeapMux escuta em todas as redes:

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. Inicie o LeapMux novamente. Se um proxy reverso apontar para o Hub, altere a porta nele também.

No Docker, altere apenas a porta do host: `-p 127.0.0.1:4400:4327`.

### “another Hub is already running” {#another-hub-is-already-running}

O banco de dados permite apenas um Hub por vez. Após uma falha inesperada ou uma queda de energia, ele considera o Hub antigo em execução por até 30 segundos.

1. Aguarde 30 segundos e inicie o Hub novamente.
2. Se a mensagem aparecer de novo, há um segundo Hub usando o mesmo banco de dados. Encontre-o e pare-o.

### “the data directory is in use by another instance” {#the-data-directory-is-in-use-by-another-instance}

O LeapMux já está em execução com esses arquivos. No seu próprio computador, o LeapMux Desktop no modo Solo e o `leapmux up` usam os mesmos arquivos. Encerre o aplicativo antes de rodar `leapmux up`. A página [Resolver problemas do LeapMux Desktop](/docs/troubleshooting/desktop-app/) descreve o caso inverso.

### “the data directory … belongs to …” {#the-data-directory--belongs-to-}

Cada diretório de dados pertence a um único modo e a uma única conta do sistema operacional. A mensagem tem uma destas causas:

- **Você usou outra conta,** por exemplo, `root` por meio do `sudo`. Rode o comando com a conta que criou o diretório.
- **Você usou outro modo,** por exemplo, `hub` com o diretório de `solo`. Dê a cada modo um diretório próprio com `--data-dir`.
- **Você moveu apenas uma parte de um diretório.** Para `solo` e `dev`, mantenha `hub/` e `worker/` juntos no diretório pai.

Você pode [mover um diretório completo](/docs/self-hosting/services/#move-the-data-directory) para outro caminho. Para usar os dados com outra conta, [restaure um backup](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

### “The program of the service … does not exist any more” ou “The service runs …, not …” {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

O serviço guarda o caminho completo do próprio programa, e agora você roda outro programa, geralmente após uma atualização.

- **O programa salvo não existe mais:** Digite `y`. O serviço passa a rodar o programa que você usou para este comando.
- **O programa salvo ainda existe:** O serviço continua a usá-lo. Para trocar de programa, pare o serviço, rode o comando que o LeapMux mostra e inicie o serviço novamente.

Consulte [Quando o programa tem um novo caminho](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path).

### “boot startup needs sudo” ou “is not in the sudoers file” {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

A inicialização com o sistema precisa do `sudo` para instalar e iniciar o serviço, e a sua conta não pode usá-lo. O próprio `sudo` também pode mostrar “Sorry, user … may not run sudo”.

- **Uma conta sem essa permissão:** Peça a um administrador que a conceda. No Debian e no Ubuntu, `sudo usermod -aG sudo alice` concede a permissão à conta `alice`. Depois disso, faça login novamente como `alice`.
- **A conta de um Hub que perdeu essa permissão de propósito,** como em [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/): Não devolva a permissão. Em vez disso, use outra conta para [reiniciar o computador](/docs/self-hosting/services/#everyday-commands).

Não rode `sudo leapmux`, porque, nesse caso, o serviço rodaria como `root`.

### O Windows recusa a senha {#windows-refuses-the-password}

O Windows guarda a senha que você informou para o serviço. Depois que você altera a senha da sua conta, o Windows não consegue mais iniciar o LeapMux. Informe a nova senha:

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` pede a senha. Se o Windows pedir permissão para conceder um direito de logon à sua conta, aprove a solicitação.

### “The native definition is missing” ou “differs from the saved configuration” {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

Outro programa ou uma alteração manual removeu ou alterou o serviço no sistema operacional. Instale-o novamente com estes comandos:

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## O LeapMux não está em execução após uma reinicialização do computador ou uma falha inesperada {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. Rode `leapmux daemon hub status` e leia estas linhas:
   - `Startup: Login` significa que o LeapMux espera até que você faça login no computador. Altere isso com `leapmux daemon hub restart --startup=boot`.
   - `Configured: false` significa que nenhum serviço está instalado. Rode `leapmux daemon hub start`.
   - `Hub: Failed` significa que a inicialização falhou ou que o LeapMux teve uma falha inesperada. O motivo está abaixo.
2. Corrija o problema indicado e rode `leapmux daemon hub start`.

O LeapMux [não inicia novamente sozinho](/docs/self-hosting/services/#after-a-crash) após uma falha inesperada ou uma inicialização malsucedida.

## Um comando é recusado porque o LeapMux está em execução {#a-command-refuses-because-leapmux-runs}

`start` funciona somente quando o LeapMux está parado. Para reiniciar uma instância em execução, use `leapmux daemon hub restart`. `disable` e `leapmux daemon worker deregister` também exigem uma instância parada; portanto, rode `stop` antes.

## “Shutdown could not be confirmed.” {#shutdown-could-not-be-confirmed}

O LeapMux não parou em três minutos. O encerramento ainda pode estar em andamento.

1. Rode `leapmux daemon hub status`. Quando ele mostrar `Stopped`, inicie o LeapMux novamente.
2. Se o LeapMux ainda estiver em execução, leia o final do log com `leapmux daemon hub logs` e rode `stop` mais uma vez.

## Outro computador não consegue abrir o LeapMux {#another-computer-cannot-open-leapmux}

O navegador do outro computador mostra “connection refused” (conexão recusada) ou fica esperando sem receber uma resposta.

1. Verifique se `leapmux daemon <mode> status` mostra `Running`.
2. Verifique o endereço. `solo` e qualquer Hub com `listen: 127.0.0.1:4327` respondem somente na mesma máquina:
   - Para `solo`, [adicione um endereço de rede](/docs/machines/phone-and-other-devices/).
   - Para um Hub atrás de um proxy, abra o endereço HTTPS do proxy.
3. Verifique se o firewall da máquina libera a porta.

## Um contêiner para imediatamente {#a-container-stops-immediately}

### “LEAPMUX_MODE must be one of: hub, worker, dev, solo” {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

O contêiner não sabe o que rodar. Adicione `-e LEAPMUX_MODE=hub` ou outro modo. A página [Rodar em um contêiner](/docs/self-hosting/containers/) traz os comandos completos.

### “The Worker is unregistered” {#the-worker-is-unregistered}

O volume não tem nenhum registro deste Worker. Ou você não o registrou, ou o contêiner usa outro volume. [Registre-o](/docs/self-hosting/containers/#run-a-worker) com o mesmo volume e inicie o contêiner novamente.

### “UID … cannot write …” {#uid--cannot-write-}

O contêiner roda com uma conta diferente da conta proprietária do diretório indicado na mensagem.

- **Um diretório do seu host:** Inicie o contêiner com `--user root`, `LEAPMUX_UID` e `LEAPMUX_GID` e informe os IDs do proprietário. Consulte [Escolher o usuário do contêiner](/docs/self-hosting/containers/#choose-the-user-of-the-container).
- **Um volume que outro UID usou antes:** Use esse UID novamente ou comece com um novo volume. Alterar o proprietário com `chown` não ajuda, porque o LeapMux vincula os próprios dados ao UID que os criou.

Para um diretório vazio do seu host, há uma terceira opção: `sudo chown -R 1000:1000 <directory>`.

### “unable to setgid to root”, “Operation not permitted” ou “Read-only file system” {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

A sua plataforma removeu permissões de que a inicialização do contêiner precisa. A seção [Restringir o contêiner](/docs/self-hosting/containers/#restrict-the-container) lista as opções para cada caso.

## Um contêiner está em execução, mas não funciona {#a-container-runs-but-it-does-not-work}

### A porta não responde {#the-port-does-not-answer}

O modo `solo` escuta somente dentro do contêiner. Use `LEAPMUX_MODE=dev` para ter um Hub e um Worker em um único contêiner. Se o modo for `hub` ou `dev`, verifique com `docker ps` se a porta está publicada, por exemplo, `127.0.0.1:4327->4327/tcp`. Nesse exemplo, a porta responde somente na mesma máquina.

### O launcher mostra “No agents available” {#the-launcher-shows-no-agents-available}

As imagens oficiais não contêm nenhum agente de programação. [Crie uma imagem que adicione um agente](/docs/self-hosting/containers/#add-a-coding-agent).

### O Hub usa o SQLite em vez do meu banco de dados {#the-hub-uses-sqlite-instead-of-my-database}

Uma variável como `LEAPMUX_HUB_STORAGE_TYPE` não tem efeito. Defina as opções de `storage` no arquivo de configuração `/home/leapmux/.config/leapmux/hub/hub.yaml`:

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### O `docker exec` não consegue acessar o LeapMux {#docker-exec-cannot-reach-leapmux}

Se o contêiner troca de usuário com `LEAPMUX_UID`, o `docker exec` roda como `root`, e o LeapMux o recusa. Adicione a conta:

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### As contas e os workspaces desapareceram no novo contêiner {#the-accounts-and-workspaces-are-gone-in-the-new-container}

O novo contêiner usa outro volume ou nenhum. O comando `docker inspect <container>` mostra o volume abaixo de `Mounts`. Inicie o contêiner novamente com o volume antigo em `/home/leapmux`.

## Páginas relacionadas {#related}

- [Rodar como serviço](/docs/self-hosting/services/): inicialização, configurações e logs.
- [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/): uma máquina está offline ou um proxy causa problemas.
- [Resolver problemas de login e dados](/docs/troubleshooting/auth-and-data/): o Hub não inicia após uma restauração ou ninguém consegue fazer login.
