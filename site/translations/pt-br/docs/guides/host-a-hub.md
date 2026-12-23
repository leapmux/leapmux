---
title: "Hospedar um Hub no seu servidor"
description: "Transforme um servidor Linux vazio em um Hub do LeapMux com HTTPS, crie sua conta de administrador com segurança e conecte duas máquinas que rodam seus agentes."
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

Neste guia, você transforma um servidor Linux vazio em um Hub com HTTPS e, depois, conecta duas máquinas a ele. O Hub é o servidor que cuida do seu login e retransmite as mensagens. Um Worker é o programa que roda seus agentes em uma das máquinas.

Você precisa de um Hub quando várias pessoas usam o LeapMux ou quando você quer acessar suas máquinas de qualquer dispositivo. Para um único computador, ou para máquinas que você acessa por SSH, [você não precisa de um Hub](/docs/getting-started/choose-a-setup/).

## Antes de começar {#before-you-begin}

- **Um servidor** com Debian 12, Ubuntu 24.04 ou uma versão posterior. Versões mais antigas não têm um pacote para o servidor web deste guia. O servidor tem um endereço IP público e uma conta que pode usar o `sudo`.
- **Um nome para o Hub,** como `hub.example.com`. O registro DNS dele aponta para o servidor. Use o nome do seu próprio Hub em todas as etapas.
- **As portas 80 e 443 abertas** no firewall. A porta 4327 permanece fechada.
- **Uma ou duas máquinas para seus agentes,** com Linux ou macOS. Seu agente de programação está instalado nelas, e você já fez login nele.

## Configurar o servidor {#set-up-the-server}

{{% steps %}}

### Criar uma conta para o Hub {#create-an-account-for-the-hub}

O Hub roda com uma conta própria, e não como `root`.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

O primeiro comando pede uma nova senha. Memorize-a, porque o `sudo` a pede depois. Pressione `Enter` nas outras perguntas. O último comando muda para a conta `leapmux`. Permaneça nesse shell até que uma etapa posterior indique que você deve sair dele.

### Instalar o LeapMux e o Caddy {#install-leapmux-and-caddy}

O Caddy é um servidor web. Ele adiciona o HTTPS em uma etapa posterior.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR` coloca o programa em `/usr/local/bin`, onde todas as contas o encontram imediatamente. Sem essa variável, o script usa `~/.local/bin`, e uma conta nova encontra um programa nessa pasta apenas depois do próximo login.

Não rode `leapmux up`, embora o script indique esse comando. Ele inicia o LeapMux para um único computador e ocupa a porta do seu Hub.

### Manter o Hub privado por enquanto {#keep-the-hub-private-for-now}

Com este arquivo, apenas os programas do servidor podem acessar o Hub. Sem ele, o Hub escuta em todas as redes.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### Criar o administrador {#create-the-administrator}

{{< callout type="warning" >}}
A primeira pessoa que abre um novo Hub se torna o administrador dele. Crie a sua conta antes de tornar o Hub acessível.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

Use o seu próprio nome no lugar de `alice` e digite uma senha com pelo menos 8 caracteres. O comando exibe `Created administrator "alice"`, com o caminho do banco de dados. Ele não precisa de `--config`, porque o seu arquivo de configuração altera apenas o endereço de escuta, e este comando não usa esse endereço.

### Iniciar o Hub {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

O LeapMux mostra o serviço que vai instalar. Digite `y`. Se, em seguida, o `sudo` pedir uma senha, digite a da conta `leapmux`. O comando exibe `Hub started.` A partir de agora, o Hub também é iniciado junto com o servidor.

### Adicionar HTTPS {#add-https}

Na primeira linha do arquivo, coloque o nome do seu Hub.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

O Caddy obtém o certificado sozinho. Aguarde um momento e abra `https://hub.example.com`. Você vê a página de login.

### Remover a permissão de usar `sudo` da conta do Hub {#remove-the-sudo-right-of-the-hub-account}

O Hub agora está acessível pela internet, e a conta dele não precisa mais do `sudo`. Saia do shell de `leapmux` com `exit`. Depois, rode estes comandos com a conta que você usou no início:

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

A reinicialização encerra todos os programas que ainda têm a permissão antiga. Aguarde um minuto e abra `https://hub.example.com` novamente. Se a página abrir, o Hub foi iniciado automaticamente.

A conta do Hub não pode mais reiniciar o serviço. Quando outra página pedir que você rode `leapmux daemon hub restart`, use a sua primeira conta e rode `sudo reboot` no lugar desse comando.

### Informar ao Hub o endereço dele {#tell-the-hub-its-address}

Faça login como administrador. Clique no botão **Menu**, no canto superior esquerdo, e escolha **Preferences…**. Depois, altere três configurações abaixo de **Administration**, nesta ordem:

1. Em **General**, defina **Public base URL** como `https://hub.example.com`.
2. Em **General**, ative **Secure cookies**. O LeapMux faz logout da sua conta. Faça login novamente e abra **Preferences…** outra vez.
3. Em **Network Access**, localize **Trusted reverse proxies**. Clique em **Add → IP Address or Range** e digite `127.0.0.1`. Adicione `::1` da mesma forma e clique em **Apply**.

Se você não vir essas páginas, clique em **Unlock Administration…** e digite a sua senha.

{{% /steps %}}

## Conectar suas máquinas {#connect-your-machines}

Siga estas etapas em cada máquina.

{{% steps %}}

### Verificar a conta {#check-the-account}

Faça login com a conta que contém o seu código e o login do seu agente. Um agente pode fazer tudo o que essa conta pode fazer, portanto nunca use `root`. A instalação e a inicialização precisam do `sudo`, mas o `sudo` deve pedir uma senha. Verifique isso:

```bash
sudo -k
sudo -n true
```

O primeiro comando faz o `sudo` esquecer uma senha que você digitou antes. O segundo tenta usar o `sudo` sem senha. Uma mensagem de erro é o resultado correto.

Se você não vir nenhuma mensagem, o `sudo` não precisa de senha, e todos os agentes da máquina podem se tornar `root`. Isso é comum na primeira conta de um servidor em nuvem, como `ubuntu`. Não use essa conta. No Debian e no Ubuntu, crie outra com `sudo adduser <name>` e `sudo usermod -aG sudo <name>` e mude para ela com `sudo -iu <name>`. Se o seu agente não estiver instalado nessa conta, instale-o. Depois, faça login no agente e clone o seu repositório.

### Instalar o LeapMux na máquina {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

Este é o mesmo comando usado no servidor. Se a conta já usa `~/.local/bin`, a forma curta `curl -fsSL https://leapmux.dev/install.sh | sh` também funciona.

Também não rode `leapmux up` aqui.

### Registrar a máquina {#register-the-machine}

No LeapMux, clique em **+** na seção **Workers** da barra lateral esquerda. Digite um **Worker name**, como `build-1`. Copie o primeiro comando da caixa de diálogo e rode-o na máquina. Ele tem este formato:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

O comando exibe `Worker registered.` Em caso de erro, consulte [Quando o registro falha](/docs/machines/outbound-worker/#when-registration-fails).

### Iniciar o Worker {#start-the-worker}

Rode na máquina o segundo comando da caixa de diálogo:

```bash
leapmux daemon worker start
```

O comando pergunta quando o LeapMux deve ser iniciado. Digite `2`, para que o Worker também rode quando ninguém tiver feito login. Depois, digite `y` e a sua senha, se o `sudo` a pedir. A caixa de diálogo agora informa que a máquina está online. Feche-a e abra-a novamente para a próxima máquina, porque cada chave funciona uma única vez.

{{% /steps %}}

## Verificar o resultado {#check-the-result}

No seu próprio computador, [instale o comando `leapmux`](/docs/getting-started/installation/) e rode:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

O primeiro comando abre o navegador para você confirmar o login. O segundo envia uma mensagem criptografada até a máquina e recebe o retorno, passando pelo Hub, e exibe `latency_ms`. Agora você pode [iniciar um agente](/docs/agents/start-an-agent/) nela.

## Se algo der errado {#if-something-goes-wrong}

- **O navegador não mostra nenhuma página ou mostra um erro de certificado:** Verifique se o registro DNS aponta para o servidor e se as portas 80 e 443 estão abertas. O comando `sudo journalctl -u caddy -n 50` mostra por que o Caddy não obteve um certificado.
- **A página mostra “Create the first administrator account” (crie a primeira conta de administrador):** O Hub não tem administrador. Crie a conta imediatamente, antes que outra pessoa o faça.
- **O Hub não inicia:** No servidor, mude para a conta dele com `sudo -iu leapmux`. Rode `leapmux daemon hub status` e procure a mensagem em [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/).
- **Um Worker não inicia, ou uma máquina permanece offline:** Rode `leapmux daemon worker status` na máquina e consulte [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/).

## Próximos passos {#next-steps}

- [Lista de verificação para produção](/docs/self-hosting/production-checklist/): o que adicionar antes que outras pessoas usem o Hub.
- [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/): faça o seu primeiro backup.
- [Administrar um Hub em execução](/docs/self-hosting/admin-cli/): crie contas para a sua equipe.
