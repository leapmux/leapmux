---
title: "Acessar um serviço em outra máquina"
description: "Abra um banco de dados, um servidor de desenvolvimento ou o SSH de outra máquina em uma porta do seu computador, com o LeapMux Desktop ou o leapmux tunnel."
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

Um túnel torna uma porta de outra máquina disponível no seu próprio computador. Use-o para conectar um cliente de banco de dados, um script ou o `ssh` a um serviço que somente a outra máquina consegue acessar. O tráfego passa pelo LeapMux com criptografia de ponta a ponta, portanto você não abre nenhuma porta na outra máquina.

Para ver uma página da web em outra máquina, você não precisa de um túnel. Abra uma [aba de navegador](/docs/workspace/browser/) nessa máquina e digite a porta no campo de endereço, por exemplo, `5173`.

## Escolher um método {#choose-a-way}

| O que você quer fazer | O que usar |
| --- | --- |
| Clicar em vez de digitar um comando | [**Add Tunnel…** no LeapMux Desktop](#in-leapmux-desktop) |
| Abrir uma porta a partir de um shell ou de um script no seu computador | [`leapmux tunnel forward`](#from-a-shell) |
| Usar o `ssh` com uma máquina atrás de um firewall | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| Dar a um agente uma porta de outra máquina | [Os mesmos comandos em uma aba](#from-a-tab-in-leapmux) |

Em um navegador, o menu não tem **Add Tunnel…**, porque uma página da web não pode abrir uma porta no seu computador. Nesse caso, use o comando.

## No LeapMux Desktop {#in-leapmux-desktop}

1. Na seção **Workers** da barra lateral esquerda, clique com o botão direito na máquina e escolha **Add Tunnel…**.
2. Mantenha **Port forwarding** selecionado.
3. Digite a porta do serviço em **Target port**, por exemplo, `5432`.
4. Mantenha `127.0.0.1` em **Target address** se o serviço rodar nessa máquina. Para um serviço em outro computador da rede dela, digite o endereço desse computador.
5. Clique em **Create**. O túnel aparece abaixo da máquina, por exemplo, `127.0.0.1:5432 → 127.0.0.1:5432`.
6. Conecte o seu programa a `127.0.0.1:5432` no seu próprio computador.

Se o seu computador já usa essa porta, digite uma porta livre em **Bind port**. **Bind address** aceita somente o seu próprio computador, porque um túnel não tem senha. Para abrir a porta na sua rede, use o [comando](#from-a-shell).

Para encerrar o túnel, clique nele com o botão direito e escolha **Delete…**. **Delete All Desktop Tunnels…** no menu da máquina encerra todos eles. Eles também são encerrados quando você faz logout ou encerra o LeapMux Desktop.

A lista pode conter um túnel que você não adicionou. **Open in System Browser** em uma [aba de navegador](/docs/workspace/browser/) adiciona um túnel para mostrar uma página de `localhost` de outra máquina. Ele permanece até que você o exclua.

### Acessar uma rede inteira com SOCKS5 {#reach-a-whole-network-with-socks5}

Escolha **SOCKS5** para acessar muitos endereços na rede da máquina com um único túnel. O LeapMux abre um proxy SOCKS5 em `127.0.0.1:1080`. Defina esse proxy no seu programa, por exemplo:

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## Em um shell {#from-a-shell}

Você precisa do comando `leapmux` no seu computador e deve ter feito login. Consulte [Usar a linha de comando](/docs/cli/cli-guide/). Substitua `db-box` pelo nome da sua máquina:

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

As três partes são a porta no seu computador, o endereço ao qual a máquina se conecta e a porta desse endereço. O túnel permanece aberto até que você pressione `Ctrl+C`. Com `0` como a primeira porta, o LeapMux escolhe uma porta livre e a exibe.

Para uma máquina da sua configuração de SSH, use `--ssh <host>` no lugar de `--worker`.

A porta fica aberta apenas para programas no seu computador. Para abri-la em toda a sua rede, coloque um endereço na frente, por exemplo, `0.0.0.0:8080:127.0.0.1:3000`. O túnel não tem senha, portanto, nesse caso, todas as pessoas na rede podem usar o serviço.

### Usar o SSH pelo LeapMux {#use-ssh-through-leapmux}

`leapmux tunnel connect` conecta um programa diretamente a uma porta, sem uma porta no seu computador. Este comando faz login no servidor SSH de `build-box`, embora você mesmo não consiga acessar essa máquina:

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

Aqui, `127.0.0.1` é a própria máquina, porque `build-box` abre a conexão.

## Em uma aba no LeapMux {#from-a-tab-in-leapmux}

Um agente ou um script em uma aba pode rodar os mesmos comandos. Nesse caso, a porta é aberta na máquina que roda a aba, e não no seu computador. Para obter uma porta no seu próprio computador, rode o comando em um shell fora do LeapMux.

- Somente programas nessa máquina podem usar a porta. O LeapMux recusa um endereço como `0.0.0.0`.
- Sem `--worker`, o túnel vai para a máquina da aba.
- O túnel é encerrado quando o comando termina ou a aba é fechada.

A seção **Workers** mostra o túnel abaixo da máquina que ele acessa. Para encerrá-lo ali, clique nele com o botão direito e escolha **Stop…**.

## Se algo der errado {#if-something-goes-wrong}

- **O LeapMux não consegue abrir a porta:** Outro programa no seu computador a usa. Escolha outra **Bind port** ou outro primeiro número no comando.
- **O túnel é aberto, mas o seu programa não recebe resposta:** O serviço não está em execução ou usa outro endereço. Verifique-o em um terminal nessa máquina.
- **“Stopped. Worker key changed.” (parado, porque a chave do Worker mudou):** Clique em **Verify Worker Key** e [verifique a chave da máquina](/docs/machines/workers/#when-the-key-of-a-machine-changed) antes de aceitá-la.

## Páginas relacionadas {#related}

- [Adicionar uma máquina por SSH](/docs/machines/ssh-hosts/): primeiro, conecte a outra máquina.
- [Comandos para túneis](/docs/reference/commands/workers-and-events/#leapmux-tunnel): todas as opções.
- [Criptografia](/docs/security/cryptography/): como um túnel verifica a chave da outra máquina.
