---
title: "Resolver problemas de máquinas e rede"
description: "Resolva problemas de uma máquina offline, um Worker que não pode ser registrado, uma conexão SSH que falha e um Hub que não funciona atrás de um proxy reverso."
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

Use esta página quando o LeapMux não consegue acessar uma das suas máquinas ou quando um Hub não funciona atrás de um proxy reverso. Cada seção começa com o que você vê.

Muitas verificações funcionam em apenas um computador, portanto cada uma delas indica onde deve ser feita. Um Worker é o programa do LeapMux na máquina que roda seus agentes. Um Hub é o servidor que conecta você aos seus Workers.

## Uma máquina aparece como offline {#a-machine-shows-offline}

A máquina tem um ponto vermelho na seção **Workers**, ou o launcher não a oferece. O Worker dela não tem conexão com o Hub.

O Worker tenta se conectar novamente sozinho, pelo menos a cada quatro minutos. Não o reinicie agora, porque os agentes dele ainda podem estar trabalhando, e uma reinicialização os encerra. Faça estas verificações na ordem indicada:

1. **No seu computador:** Clique em **Refresh Status** abaixo do nome da máquina. Se você tiver a linha de comando, rode `leapmux worker list`. Se o ponto ficar verde ou se a coluna `ONLINE` mostrar `true`, a máquina está funcionando normalmente.
2. **Na máquina:** Verifique se ela está ligada, fora do modo de suspensão e conectada à rede.
3. **Na máquina:** Rode `leapmux daemon worker status` e leia estas linhas:
   - `Registration: Unregistered`: Consulte [O Worker não está registrado](#the-worker-is-unregistered).
   - `Worker: Stopped` ou `Worker: Failed`: Rode `leapmux daemon worker start`.
   - `Hub:` mostra um endereço errado: [Registre o Worker novamente](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) com o endereço correto.
   - `Connection: Disconnected`: Leia `Last error` e continue com a próxima verificação.
4. **Na máquina:** Abra o endereço do Hub, por exemplo, com `curl -sI https://hub.example.com/`. Se não houver resposta, um firewall, um proxy ou o DNS da máquina bloqueia o acesso, ou o Hub não está em execução. A máquina precisa de conexões de saída para a porta do Hub e não precisa de nenhuma conexão de entrada.
5. **Na máquina:** Rode `leapmux daemon worker logs -n 100` e procure a última mensagem nesta tabela.

| O que o log informa | Causa | O que fazer |
| --- | --- | --- |
| `connection refused`, `no such host` ou tempo limite esgotado | A máquina não consegue acessar o Hub. | Faça a verificação 4. Se o Hub escuta somente em `127.0.0.1`, as outras máquinas precisam do [endereço do proxy](/docs/self-hosting/reverse-proxy/) dele. |
| `no such host` ou tempo limite esgotado, no Linux, quando o endereço do Hub termina em `.local` | No Linux, o comando `leapmux` procura nomes apenas em `/etc/hosts` e no DNS. Um nome `.local` geralmente vem do mDNS, o sistema de nomes da rede local. O comando não usa o mDNS. | Adicione o endereço IP e o nome do Hub ao `/etc/hosts` da máquina, por exemplo, `192.168.1.20 nas.local`. |
| `x509: certificate …` | A máquina não confia no certificado do Hub. | Use um certificado público ou adicione a sua própria autoridade certificadora ao sistema da máquina. |
| `HTTP 401` ou `HTTP 403` | O Hub não conhece o Worker, ou um proxy o recusa. | Consulte [HTTP 401 ou HTTP 403](#http-401-or-http-403). |
| `HTTP 426 Upgrade Required` | O proxy não encaminha conexões WebSocket. | Encaminhe as conexões sob `/ws/`. Consulte [Proxy reverso](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do). |
| `disconnected from hub, reconnecting...` repetidamente, sempre após o mesmo intervalo | O proxy fecha cedo demais as conexões sem atividade. | Defina o tempo limite dele como um minuto ou mais. |
| `the hub refused this worker's public keys` | O Hub tem outras chaves para este Worker. | Consulte [O Hub recusou as chaves](#the-hub-refused-the-keys-of-a-worker). |
| `the hub reports that this worker was deleted` | Alguém removeu o Worker. | [Registre-o novamente](/docs/machines/outbound-worker/). |

Se o log não mostrar nenhuma nova tentativa por mais de quatro minutos, reinicie o Worker com `leapmux daemon worker restart`. Isso encerra os agentes e os shells dele. Em seguida, os agentes são iniciados novamente de forma automática.

As verificações na máquina são diferentes para dois tipos de máquina:

- **Uma máquina à qual o LeapMux se conecta por SSH:** Consulte [Uma máquina não se conecta por SSH](#a-machine-does-not-connect-over-ssh).
- **Um Worker em um contêiner:** Rode `docker logs <container>` em vez de `leapmux daemon worker logs`.

### HTTP 401 ou HTTP 403 {#http-401-or-http-403}

O Worker mantém o próprio registro e tenta novamente. Primeiro, descubra quem o recusa.

- **Um proxy o recusa:** Este é o motivo mais comum do 403. O proxy exige um login em `/ws/worker`. Desative essa exigência para `/ws/`, porque o Worker envia o próprio token ao Hub.
- **O Hub não conhece o token:** Após cinco recusas com 401, o log informa isso. A causa é uma destas:
  - O Worker pertence a outro Hub.
  - Alguém o removeu há mais de sete dias.
  - O banco de dados do Hub foi restaurado de um backup mais antigo.
  - Um administrador alterou o pepper dos tokens ou substituiu o `encryption.key`. Isso afeta todos os Workers do Hub.

Se o Hub não conhecer mais o token, registre o Worker novamente:

1. **No aplicativo:** Se a lista **Workers** ainda mostrar a máquina, escolha **Deregister…** no menu dela.
2. **Na máquina:** Rode `leapmux daemon worker stop`.
3. **Na máquina:** Exclua `credentials.json` do diretório de dados, que é `~/.local/share/leapmux/worker` por padrão.
4. [Registre a máquina](/docs/machines/outbound-worker/) novamente.

Não exclua `worker.db`. Esse arquivo contém os títulos dos seus workspaces e a memória compartilhada. Se o LeapMux pedir, na etapa 1, que você aceite a remoção da única cópia, aceite: a máquina traz a própria cópia de volta depois que você a registra novamente.

### O Worker não está registrado {#the-worker-is-unregistered}

`start` ou `run` informa “the Worker is unregistered”. A máquina não tem nenhum registro no diretório de dados que o comando usa.

- Se você nunca registrou a máquina, [registre-a](/docs/machines/outbound-worker/).
- Se você usou `--data-dir` ou `--config` com `register`, use a mesma opção agora.
- Se você rodou `register` com outra conta, por exemplo, com `sudo`, use essa conta ou registre a máquina novamente com a conta correta.

### O Hub recusou as chaves de um Worker {#the-hub-refused-the-keys-of-a-worker}

O Hub salva as chaves de um Worker no momento do registro. Se as chaves no arquivo `credentials.json` do Worker mudarem depois, o Hub o recusa, e o Worker é encerrado.

- **Um Worker que você registrou:** [Registre-o novamente](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) no mesmo Hub.
- **O Worker do LeapMux Desktop, de `solo` ou de `dev`:** Reinicie o LeapMux. Ele registra um novo Worker automaticamente.

## Uma máquina está online, mas mostra “Connection interrupted” {#a-machine-is-online-but-says-connection-interrupted}

O Hub vê a máquina, mas a sua janela perdeu a própria conexão com ela. Isso acontece após uma suspensão ou uma mudança de rede. Clique em **Retry Connection** abaixo do nome da máquina. Se isso não ajudar, recarregue a página. Os agentes continuam trabalhando durante esse tempo.

## O LeapMux informa “Worker public key changed” {#leapmux-says-worker-public-key-changed}

A máquina apresenta uma chave diferente da anterior. O LeapMux não envia nada a ela até que você decida. Primeiro, escolha **Reject**. Em seguida, rode `leapmux daemon worker status` na máquina e [compare as chaves](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## Não consigo registrar um Worker {#i-cannot-register-a-worker}

Leia a mensagem de `leapmux daemon worker register`. A seção [Quando o registro falha](/docs/machines/outbound-worker/#when-registration-fails) explica as mensagens.

## Uma máquina não se conecta por SSH {#a-machine-does-not-connect-over-ssh}

O LeapMux roda o comando `ssh` em um dos seus computadores: o seu próprio computador ou o Worker que a lista mostra depois de `via`. Faça esta verificação nele:

```bash
ssh -o BatchMode=yes <machine> true
```

Se o comando mostrar um erro, o problema está na sua configuração de SSH, e não no LeapMux. O LeapMux Desktop pode pedir uma senha, portanto um erro sobre uma senha não importa nesse caso. Se o comando não mostrar nada, procure o texto que o LeapMux mostra abaixo do nome da máquina:

- **“Sign-in required” (login necessário):** O LeapMux precisa da sua senha ou frase secreta e nunca a pede durante uma tentativa automática. Clique em **Sign In**.
- **“Permission denied” (permissão negada):** A máquina recusou a sua chave, ou o LeapMux não pôde pedir uma senha. Somente o LeapMux Desktop pede senhas. Com o `leapmux up` ou outro Worker, use uma chave sem frase secreta ou carregue a chave no `ssh-agent`.
- **“SSH host key changed” (a chave de host SSH mudou):** Consulte [SSH host key changed](/docs/machines/ssh-hosts/#ssh-host-key-changed).
- **“OpenSSH client ('ssh') was not found on PATH” (cliente OpenSSH não encontrado no PATH):** Instale o OpenSSH no computador que roda o `ssh` e reinicie o LeapMux nele.
- **“unsupported remote platform” ou “unsupported remote OS” (plataforma ou sistema remoto não compatível):** Por SSH, o LeapMux é compatível com o Linux (`amd64`, `arm64`) e com o macOS em Apple Silicon. No caso do Windows, [instale o LeapMux na máquina](/docs/machines/outbound-worker/).
- **“is mounted noexec” ou “is not writable” (a pasta não permite rodar programas ou não permite gravação):** Escolha outra pasta em **Remote dir** nas [opções avançadas](/docs/machines/ssh-options/#advanced-options).
- **“direct transport mode requires a valid http(s) Hub URL”:** O LeapMux não tem um endereço que a máquina possa abrir. Defina **Transport** como **Auto** ou [adicione um endereço](/docs/machines/ssh-options/#direct-in-solo-mode).
- **“identity_file … must reside inside …”:** Mova a chave privada para `~/.ssh` ou defina `IdentityFile` na sua configuração de SSH.

### O LeapMux Desktop não pede uma senha {#leapmux-desktop-does-not-ask-for-a-password}

Abra **Preferences → Desktop → Interactive SSH authentication**. A seção **Diagnostics** mostra o que o LeapMux encontrou.

- **As perguntas estão desativadas:** Ative **Enable interactive SSH prompts**. Verifique também se **Require non-interactive SSH only** está desativado nas opções da máquina.
- **O OpenSSH é anterior à versão 8.5:** Atualize o OpenSSH e clique em **Refresh**.
- **“SSH agent: Not detected” (agente SSH não detectado):** Um aplicativo que você inicia pela área de trabalho nem sempre vê `SSH_AUTH_SOCK`. Defina `IdentityAgent` em `~/.ssh/config` ou exporte `SSH_AUTH_SOCK` no perfil do seu shell de login. Em seguida, clique em **Refresh**. Isso também se aplica aos agentes SSH do 1Password, do Secretive e do Bitwarden.
- **Nenhuma opção para salvar uma senha no Linux:** O LeapMux precisa do programa `secret-tool` e de um repositório de senhas em execução, como o GNOME Keyring.

### O LeapMux pede novamente uma senha salva {#leapmux-asks-again-for-a-saved-password}

O LeapMux usa uma senha salva somente para a mesma chave de servidor e a mesma pergunta. Se o servidor recusar a senha uma vez, o LeapMux não a enviará novamente. Clique em **Sign In** e digite a senha novamente. Para excluir a senha antiga, escolha **Forget Saved Password** no menu da máquina.

### O aplicativo web informa que não pode rodar SSH {#the-web-app-says-that-it-cannot-run-ssh}

Um navegador não pode rodar o `ssh`. A seção [Escolher a máquina que roda o ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) mostra três maneiras de adicionar uma máquina desse tipo.

### Meus agentes remotos pararam depois que removi uma máquina {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…** também encerra os agentes, a menos que você desmarque **Deregister linked LeapMux Worker**. Para fechar apenas a conexão, escolha **Disconnect SSH**.

## A página carrega, mas os terminais não se conectam {#the-page-loads-but-terminals-do-not-connect}

O aplicativo abre no endereço do seu proxy, mas os terminais ficam vazios, e as alterações de outras janelas não aparecem. O proxy não repassa corretamente as conexões WebSocket.

No servidor, consulte o log do Hub com `leapmux daemon hub logs`:

- **`websocket upgrade failed` com `is not authorized for Host`:** O proxy altera o cabeçalho `Host` ou remove a porta. Repasse o cabeçalho sem alterações. No nginx em uma porta diferente da 443, use `$http_host` em vez de `$host`.
- **Nenhuma mensagem:** O proxy não encaminha a conexão. Compare o seu arquivo com os [arquivos testados](/docs/self-hosting/reverse-proxy/).

## Preciso fazer login repetidamente atrás de um proxy {#i-must-sign-in-again-and-again-behind-a-proxy}

1. Observe o endereço no seu navegador. Se **Secure cookies** estiver ativado ou se **Public base URL** tiver o mesmo host com `https://`, o login funciona somente em um endereço com `https://`. Com `http://`, o navegador recusa o cookie.
2. Siga [a etapa das três configurações do Hub](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Respeite a ordem indicada nela. Depois dessa etapa, todos devem fazer login mais uma vez.
3. Se o login expirar somente após alguns dias sem uso, aumente a [duração da sessão](/docs/self-hosting/configuration-reference/#hub-settings).

## Todas as sessões mostram o endereço do proxy {#all-sessions-show-the-address-of-the-proxy}

A lista de sessões mostra um único endereço para todos, ou uma senha incorreta de um usuário bloqueia os outros. O Hub ainda não confia no seu proxy.

1. Adicione o endereço do proxy em **Preferences → Administration → Network Access → Trusted reverse proxies**. Para um Hub em um contêiner, esse endereço é [o gateway da rede do Docker](/docs/self-hosting/reverse-proxy/#other-setups). Se **Secure cookies** estiver desativado e **Public base URL** não tiver `https://`, todas as pessoas que usam o LeapMux por meio desse proxy devem fazer login novamente após essa alteração.
2. Se nada mudar, verifique qual cabeçalho o proxy define. O Hub lê `X-Forwarded-For`, a menos que você selecione `Forwarded` em **Header of the trusted proxies**, na mesma página. Se o proxy definir somente o outro cabeçalho, o Hub não saberá o endereço de nenhum usuário.

## Páginas relacionadas {#related}

- [Suas máquinas (Workers)](/docs/machines/workers/): o que cada status e cada botão significa.
- [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/): um Hub ou um Worker que não inicia.
- [Resolver problemas de login e dados](/docs/troubleshooting/auth-and-data/): contas, chaves de acesso e o banco de dados.
