---
title: "Criptografia"
description: "O protocolo entre o aplicativo e um Worker, para quem o avalia: handshake pós-quântico Noise_NK, algoritmos, substituição de chaves, limites e formatos."
type: docs
weight: 5
llms_full: false
source_blob: 3856924334d956547be99a2195612644de140caa
---

Esta página especifica o canal criptografado entre um cliente e um Worker. Ela se destina a quem avalia o protocolo. Para saber o que o canal protege na prática, leia primeiro a página [Modelo de confiança](/docs/security/trust-model/).

Um cliente é um navegador, o LeapMux Desktop, o comando `leapmux` ou outro Worker. O cliente é o iniciador, e o Worker é o respondedor.

## O handshake {#the-handshake}

O LeapMux usa um handshake `Noise_NK` híbrido pós-quântico. `NK` significa que o iniciador é anônimo e conhece a chave estática do respondedor. Quem apenas grava o tráfego precisa quebrar tanto o P-521 quanto o ML-KEM-1024 para lê-lo.

```mermaid
sequenceDiagram
    participant C as Cliente
    participant H as Hub (retransmissão)
    participant W as Worker

    C->>H: 1. Pede as chaves públicas e o modo do Worker
    H-->>C: Chaves (P-521, ML-KEM-1024, SLH-DSA) e modo
    Note over C: Compara as chaves com as chaves salvas
    C->>H: 2. OpenChannel (modo, mensagem 1)
    Note over H: Autentica o chamador
    H->>W: ID de usuário do chamador, mensagem 1
    W-->>H: Modo, mensagem 2 assinada
    H-->>C: ID de usuário, mensagem 2
    Note over C,W: Os dois lados têm as chaves de sessão
    C->>W: 3. Ping criptografado pelo WebSocket
    W-->>C: Pong criptografado
    Note over C: No primeiro contato, salva as chaves do Worker
```

As etapas 1 e 2 são chamadas ao Hub por HTTPS. Depois delas, o canal opera pelo WebSocket `/ws/channel`. O cliente usa o canal somente depois que o Ping é bem-sucedido. O Ping prova que o Worker possui as chaves correspondentes.

### Algoritmos {#algorithms}

| Finalidade | Clássico | Pós-quântico |
| --- | --- | --- |
| Acordo de chaves com sigilo de encaminhamento (forward secrecy) | ECDH P-521, chaves efêmeras | ML-KEM-1024 (FIPS 203), chave efêmera |
| Autenticação do Worker | Troca P-521 com a chave estática do Worker (`es`) | Encapsulamento para a chave ML-KEM-1024 estática do Worker e uma assinatura SLH-DSA-SHAKE-256f (FIPS 205) sobre o hash do handshake |
| Criptografia das mensagens | ChaCha20-Poly1305 | |
| Hash e derivação de chaves | BLAKE2b | |

O rótulo da suíte é `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. O handshake combina dois segredos P-521 e dois segredos ML-KEM nas chaves de sessão. A entrada do P-521 é a coordenada x compartilhada em formato bruto (66 bytes).

### O que a transcrição do handshake abrange {#what-the-transcript-covers}

O hash do handshake abrange os valores a seguir, portanto uma alteração em um deles faz o handshake falhar:

- O rótulo da suíte
- Um prólogo com o ID do modo e o ID exato do Worker
- As três chaves públicas estáticas do Worker
- Todas as mensagens do handshake

O Worker assina esse hash em um domínio de assinatura separado. O cliente verifica a assinatura antes de usar a sessão. Cada quadro posterior autentica o próprio ID de canal e os próprios sinalizadores.

### O que um quadro mostra {#what-a-frame-shows}

O Hub lê duas partes de cada quadro: o ID do canal e um sinalizador que marca as partes de uma mensagem dividida. Ele precisa desses dados para retransmitir o quadro e para limitar o tamanho de uma mensagem.

O ID de correlação, que associa uma solicitação à resposta dela, fica dentro da parte criptografada. Portanto, o Hub não consegue ver qual resposta pertence a qual solicitação. Ele ainda vê o tamanho e o horário de cada quadro.

### Modo {#mode}

`post-quantum` é o único modo e também o padrão. O cliente envia o ID do modo nos quatro primeiros bytes da mensagem 1 (big-endian), e o Worker precisa retornar o mesmo ID. Um ID ausente, desconhecido ou diferente encerra o handshake. Não há fallback para um modo mais fraco.

A configuração é `encryption_mode`, ou `--encryption-mode` na linha de comando. Ela aceita `pq` e `post_quantum` como grafias alternativas. Qualquer outro valor impede a inicialização.

### A identidade do chamador {#the-identity-of-the-caller}

O handshake não autentica o cliente. O Hub autentica o chamador e informa ao Worker o ID de usuário e as permissões do chamador. O Worker executa todas as solicitações do canal com essa identidade. É por isso que a criptografia [não protege você de um Hub comprometido](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## Limites de um canal {#limits-of-a-channel}

| Propriedade | Valor | Efeito |
| --- | --- | --- |
| Bytes da mensagem em um quadro | 65.511 bytes | O LeapMux divide uma mensagem maior em vários quadros. |
| Mensagens com uma mesma chave, limite flexível | 2³¹ − 1 | O cliente substitui a chave. |
| Mensagens com uma mesma chave, limite rígido | 2³² − 1 | A criptografia e a descriptografia falham. |
| Idade de uma chave | 1 hora | O cliente substitui a chave. |
| Idade de uma chave, limite rígido | 70 minutos | O cliente fecha o canal e inicia um novo handshake. |
| Tempo mínimo entre duas substituições de chave | 50 minutos | O Worker recusa uma solicitação feita antes disso, a menos que o limite flexível de mensagens tenha sido atingido. |
| Um quadro que não pode ser descriptografado | | O lado que detecta isso fecha o canal. |
| Uma mensagem | 16 MiB por padrão, no máximo 64 MiB (`max_message_size_bytes`), mais 64 KiB para o envelope | O Hub impõe esse tamanho sem descriptografar a mensagem. |

O Hub permite uma mensagem dividida por vez em cada canal e direção. Um Worker recusa um ID de canal que já está em uso antes de executar qualquer operação pós-quântica de alto custo.

## Substituição da chave de um canal ativo {#replacing-the-key-of-a-live-channel}

O cliente substitui a chave sem fechar o canal, portanto os chats, os terminais e os túneis continuam.

- Cada substituição combina três novos segredos com a chave atual: um acordo P-521 entre duas chaves efêmeras, um encapsulamento para a chave ML-KEM-1024 estática do Worker e uma troca ML-KEM-1024 efêmera.
- Em cada direção, a próxima chave é derivada com duas etapas de HKDF.
- O receptor mantém a chave anterior por 10 segundos, para os quadros que ainda estão a caminho.
- A chave atual autentica a substituição. Quem apenas descobre a chave atual e escuta o tráfego não consegue calcular a próxima chave. Quem descobre a chave atual e também consegue alterar o tráfego pode forjar uma substituição.

O cliente verifica a idade da chave durante o uso, enquanto o canal está ocioso e depois que o computador sai da suspensão. Mesmo assim, o fim de uma credencial [fecha o canal](/docs/security/end-access/).

## As chaves de um Worker {#the-keys-of-a-worker}

`leapmux daemon worker register` cria os três pares de chaves estáticas na máquina do Worker. O LeapMux não envia as chaves privadas para outra máquina. Elas ficam em [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker), sem criptografia.

O Hub vincula permanentemente as chaves públicas ao ID do Worker e recusa uma conexão com outras chaves. Portanto, um Worker não pode alterar as próprias chaves. Novas chaves exigem um novo registro, e isso cria um novo ID de Worker.

Uma credencial do Hub roubada de um Worker, sem as chaves privadas, não consegue responder a um handshake. Mesmo assim, ela permite as ações a seguir, portanto proteja o arquivo:

- Obter tokens de delegação, que agem em nome do proprietário do Worker, e encerrá-los.
- Substituir a conexão ativa do Worker, o que o deixa offline.
- Cancelar o registro do Worker.
- Ler os IDs das abas do Worker e remover essas abas.

Se um registro for interrompido, o Worker poderá concluí-lo mais tarde. Para isso, ele precisa assinar um desafio com a chave privada e, em seguida, recebe uma nova credencial do Hub.

### Formato da chave pública {#format-of-the-public-key}

A chave pública completa é o texto hexadecimal em letras minúsculas das partes a seguir, nesta ordem:

| Parte | Tamanho |
| --- | --- |
| Ponto P-521, não comprimido (SEC 1) | 133 bytes |
| Chave de encapsulamento ML-KEM-1024 | 1.568 bytes |
| Chave pública SLH-DSA-SHAKE-256f | 64 bytes |

A forma curta é o digest SHA-256 desses bytes, em 64 dígitos hexadecimais. `leapmux daemon worker status` mostra o digest na linha `Key SHA-256`. O log do Worker mostra as duas formas na entrada `worker initialized`, como `public_key_hex` e `key_sha256`.

### Onde os clientes guardam as chaves {#where-clients-remember-the-keys}

Um cliente confia nas chaves de um Worker no primeiro contato, depois que a assinatura e o Ping são bem-sucedidos, e as salva. Esse é o modelo de confiança no primeiro uso (TOFU, trust on first use). Nesse momento, somente o Hub declara que as chaves pertencem ao Worker, e o cliente não tem como verificar isso. Depois, ele não se conecta quando as chaves são diferentes.

| Cliente | Local | O que acontece quando a chave é diferente |
| --- | --- | --- |
| Navegador e LeapMux Desktop | O banco de dados `leapmux-trust` do navegador, separado para cada conta. As entradas expiram após um ano sem uso. | O aplicativo mostra as duas chaves e pergunta o que você quer fazer. |
| Comando `leapmux` | `pins.json`, um para cada Hub, no diretório de estado do comando | O comando para e exibe o novo digest. |
| Um Worker que se conecta a outro Worker | `cross-worker-pins.json` no diretório de estado do Worker | A conexão falha e informa o novo digest. |

Um túnel do LeapMux Desktop usa as chaves do aplicativo. Ele mantém a chave com a qual foi iniciado e é encerrado quando o Hub anuncia outra.

A página [Suas máquinas (Workers)](/docs/machines/workers/) mostra como comparar uma chave alterada e como remover uma chave salva.

## Conformidade {#conformance}

A implementação em Go (Worker e comando `leapmux`) e a implementação em TypeScript (navegador e LeapMux Desktop) rodam os mesmos vetores de teste para a transcrição do handshake, a derivação de chaves e a substituição de chaves.

## Páginas relacionadas {#related}

- A página [Modelo de confiança](/docs/security/trust-model/) explica o que o canal protege e o que ele não protege.
- A página [Criptografia e dados](/docs/security/encryption-and-data/) descreve a criptografia do banco de dados do Hub.
