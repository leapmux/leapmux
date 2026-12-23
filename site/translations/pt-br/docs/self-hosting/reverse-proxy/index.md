---
title: "Proxy reverso"
description: "Dê ao seu Hub do LeapMux um endereço HTTPS com Caddy, nginx, Traefik, HAProxy ou Apache: arquivos de configuração testados, configurações do Hub e verificações."
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

O Hub não oferece HTTPS por conta própria. Coloque um proxy reverso à frente dele, e as pessoas e os Workers se conectarão a `https://hub.example.com`. Esta página contém arquivos de configuração testados para cinco proxies.

Se você ainda não tem um proxy, use o Caddy. Ele obtém e renova o certificado automaticamente.

## Antes de começar {#before-you-start}

- **O Hub está em execução e tem um administrador.** A primeira pessoa que abre um novo Hub se torna o administrador dele. Crie a sua conta antes de tornar o Hub acessível, por exemplo com [`leapmux recover create-admin`](/docs/self-hosting/recover/).
- **Até que o Hub tenha um administrador,** ele responde somente em um endereço IP, em `localhost`, em um nome de host da opção `listen` dele e no endereço público dele. Em qualquer outro nome de host, ele responde com o status `421`.
- **O Hub tem um nome de host próprio,** como `hub.example.com`, e a entrada de DNS aponta para o seu servidor. Um caminho como `https://example.com/leapmux` não funciona.
- **As portas 80 e 443 estão abertas** no firewall do servidor.

Para o LeapMux no modo Solo, aplicam-se as mesmas etapas. Primeiro, [defina uma senha](/docs/machines/phone-and-other-devices/). Sem uma senha, o primeiro visitante pode defini-la.

## Configurar o HTTPS {#set-up-https}

{{% steps %}}

### Vincular o Hub ao loopback {#bind-the-hub-to-loopback}

Ninguém deve acessar o Hub sem passar pelo proxy. Inclua isto no [arquivo de configuração](/docs/self-hosting/configuration/) do Hub e reinicie-o:

```yaml
listen:
  - "127.0.0.1:4327"
```

No modo Solo, este é o padrão.

### Configurar o proxy {#configure-the-proxy}

Copie o arquivo do seu proxy. O título de cada bloco é o caminho do arquivo no Debian e no Ubuntu. Substitua `hub.example.com` pelo seu nome de host.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 ou posterior. Você não precisa de um certificado.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

Carregue o novo arquivo:

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
Primeiro, obtenha um certificado, por exemplo com o [Certbot](https://certbot.eff.org/). O arquivo usa os caminhos do Certbot.

O arquivo exige o nginx 1.25.1 ou posterior. O Debian 12 e o Ubuntu 24.04 têm uma versão mais antiga. Nessas versões, exclua a linha `http2 on;` e escreva `listen 443 ssl http2;` no lugar de `listen 443 ssl;`.

{{< config-file file="nginx.conf" lang="nginx" >}}

Verifique e carregue o novo arquivo:

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 ou posterior. O primeiro arquivo abre as portas:

{{< config-file file="traefik.yml" lang="yaml" >}}

O segundo arquivo envia as solicitações ao Hub. Altere os caminhos do certificado no final dele:

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Reinicie o Traefik.

O próprio Traefik também pode obter o certificado. Defina um resolvedor de certificados em `traefik.yml`, defina `tls.certResolver` no router e remova `tls.certificates`.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 ou posterior. Primeiro, obtenha um certificado. O arquivo PEM precisa conter a cadeia de certificados e, em seguida, a chave privada.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

Verifique e carregue o novo arquivo:

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 ou posterior. Primeiro, obtenha um certificado, por exemplo com o [Certbot](https://certbot.eff.org/). O arquivo usa os caminhos do Certbot.

{{< config-file file="apache.conf" lang="apache" >}}

Ative os módulos e o site no Debian e no Ubuntu:

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### Definir a URL pública, os cookies seguros e os proxies confiáveis {#set-the-public-url-secure-cookies-and-trusted-proxies}

Abra `https://hub.example.com` e faça login como administrador. Clique no botão **Menu**, no canto superior esquerdo, e selecione **Preferences…**. Em seguida, altere três configurações em **Administration**, nesta ordem:

1. Em **General**, defina **Public base URL** como `https://hub.example.com`. O Hub usa essa URL nos e-mails e no comando para registrar um Worker. A partir desse momento, ele também usa cookies seguros nesse endereço. Isso encerra a sessão de todas as pessoas, inclusive a sua. Faça login novamente e abra as preferências mais uma vez.
2. Em **General**, ative **Secure cookies**. Com isso, o Hub passa a usar esses cookies também em todos os outros endereços.
3. Em **Network Access**, localize **Trusted reverse proxies**. Clique em **Add → IP Address or Range** e digite `127.0.0.1`. Adicione `::1` da mesma forma e clique em **Apply**. O Hub agora conhece o endereço real de cada usuário. Se o Hub roda em um contêiner ou se o proxy está em outra máquina, use o endereço indicado em [Outras instalações](#other-setups).

Não comece pelos proxies confiáveis. Essa etapa encerraria a sessão de todas as pessoas que usam o LeapMux por meio do proxy, inclusive a sua, antes que as outras duas configurações fossem salvas.

Se você não vir essas páginas, clique em **Unlock Administration…** e confirme a sua identidade.

{{< screenshot src="preferences-admin" alt="Página Network Access das preferências de administração, com a seção Trusted reverse proxies, um aviso sobre os intervalos dos provedores, exemplos de endereços e os botões Add, Cancel e Apply" caption="Adicione o endereço do seu proxy em Trusted reverse proxies." >}}

Você pode fazer o mesmo com o comando `leapmux`. Ele exige [um login com permissões de administrador](/docs/self-hosting/admin-cli/):

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Os arquivos desta página definem `X-Forwarded-For`, que o Hub lê por padrão. Se o seu proxy definir `Forwarded`, selecione esse cabeçalho antes de adicionar os proxies confiáveis. Consulte [Como o Hub lê os cabeçalhos](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers).

### Verificar o HTTPS e o HTTP/2 {#verify-https-and-http2}

Rode isto em outro computador. O comando exibe `2 200`: o aplicativo web responde por HTTP/2.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### Registrar e iniciar um Worker por meio do proxy {#register-and-start-a-worker-through-the-proxy}

[Registre um Worker](/docs/machines/outbound-worker/) com `--hub https://hub.example.com` e inicie-o. Ele aparece na seção **Workers** com um ponto verde. Abra um terminal nele: se um prompt aparecer, as conexões WebSocket também funcionam.

{{% /steps %}}

## O que o proxy precisa fazer {#what-the-proxy-must-do}

Se você usa outro proxy ou altera um arquivo, siga estas regras:

- **Encaminhe as conexões WebSocket** cujo caminho começa com `/ws/`. As atualizações em tempo real, os terminais e os Workers usam essas conexões, que ficam abertas por horas.
- **Aguarde pelo menos um minuto** antes de fechar uma conexão inativa. O Hub envia um ping a cada 10 segundos, portanto uma conexão saudável nunca fica inativa por tanto tempo.
- **Mantenha o cabeçalho `Host`.** O Hub recusa um WebSocket quando o `Host` dele é diferente do endereço no navegador.
- **Remova os cabeçalhos `Forwarded` e `X-Forwarded-*` do cliente** e defina-os novamente a partir da conexão real. Caso contrário, um cliente poderia enviar um endereço falso.
- **Permita solicitações de até 16 MiB.** O padrão do nginx é 1 MiB, portanto o arquivo desativa esse limite. O Hub tem um limite próprio.
- **Use HTTP/1.1 na conexão com o Hub.** Os navegadores podem usar HTTP/2 na conexão com o proxy.

## Outras instalações {#other-setups}

- **Uma porta diferente de 443:** Adicione a porta a `public_url`, por exemplo `https://hub.example.com:8443`. No nginx, substitua também `$host` por `$http_host` na linha `proxy_set_header Host`, porque `$host` não tem a porta.
- **O proxy está em outra máquina:** Configure o Hub para escutar em um endereço privado e escreva esse endereço no arquivo do proxy. Adicione o endereço do proxy aos proxies confiáveis. A conexão entre eles não é criptografada, portanto use uma rede privada.
- **O Hub roda em um contêiner:** Não altere a opção `listen` dele e publique a porta com `-p 127.0.0.1:4327:4327`. O Hub vê o gateway da rede do Docker como o proxy. Confie nesse endereço, por exemplo `172.17.0.1`. O comando `docker network inspect bridge` o exibe como `Gateway`. Com o Compose, inspecione a rede `<project>_default`.
- **O Cloudflare ou o CloudFront está à frente do seu proxy:** Leia [Proxies reversos confiáveis](/docs/self-hosting/configuration/#trusted-reverse-proxies) antes de confiar nos endereços de um provedor.

## Se algo der errado {#if-something-goes-wrong}

- **A página carrega, mas os terminais e as atualizações em tempo real não funcionam:** Consulte [A página carrega, mas os terminais não se conectam](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect).
- **Um Worker se conecta e se desconecta repetidamente:** Consulte [Uma máquina aparece como offline](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).
- **Você precisa fazer login repetidamente:** Consulte [Preciso fazer login repetidamente atrás de um proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy).

## Páginas relacionadas {#related}

- [Hospedar um Hub no seu servidor](/docs/guides/host-a-hub/): todo o percurso, de um servidor vazio até dois Workers.
- [Lista de verificação para produção](/docs/self-hosting/production-checklist/): o que um Hub para uma equipe precisa ter além do HTTPS.
- [Endpoints de verificação de integridade](/docs/self-hosting/configuration-reference/#health-endpoints): os caminhos para um balanceador de carga ou uma verificação de disponibilidade.
