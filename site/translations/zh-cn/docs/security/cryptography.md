---
title: "密码学"
description: "面向审查人员介绍应用与 Worker 之间的后量子 Noise_NK 握手、其算法和限制，以及更改在传输途中的加密。"
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

本页定义客户端与 Worker 之间的加密通道，以及 [Worker 之间传递的更改](#a-change-on-its-way)的加密方式，供审查该协议的人员参考。如需了解该通道在实际使用中保护哪些内容，请先阅读[信任模型](/docs/security/trust-model/)。

客户端可以是浏览器、LeapMux Desktop、`leapmux` 命令或另一个 Worker。客户端是发起方，Worker 是响应方。

## 握手 {#the-handshake}

LeapMux 使用混合式后量子 `Noise_NK` 握手。`NK` 表示发起方是匿名的，并且已知响应方的静态密钥。仅记录流量的攻击者必须同时攻破 P-521 和 ML-KEM-1024，才能读取流量内容。

```mermaid
sequenceDiagram
    participant C as 客户端
    participant H as Hub（中继服务器）
    participant W as Worker

    C->>H: 1. 请求 Worker 的公钥和模式
    H-->>C: 密钥（P-521、ML-KEM-1024、SLH-DSA）和模式
    Note over C: 将这些密钥与已保存的密钥比较
    C->>H: 2. OpenChannel（模式、消息 1）
    Note over H: 验证调用方的身份
    H->>W: 调用方的用户 ID、消息 1
    W-->>H: 模式、已签名的消息 2
    H-->>C: 用户 ID、消息 2
    Note over C,W: 双方都持有会话密钥
    C->>W: 3. 通过 WebSocket 发送加密的 Ping
    W-->>C: 加密的 Pong
    Note over C: 首次连接时，保存 Worker 的密钥
```

步骤 1 和步骤 2 是通过 HTTPS 对 Hub 的调用。此后，通道通过 WebSocket `/ws/channel` 运行。只有在 Ping 成功之后，客户端才会使用该通道。Ping 可以证明 Worker 持有相匹配的密钥。

### 算法 {#algorithms}

| 用途 | 经典算法 | 后量子算法 |
| --- | --- | --- |
| 具有前向保密性的密钥协商 | P-521 ECDH，临时密钥 | ML-KEM-1024（FIPS 203），临时密钥 |
| Worker 的身份认证 | 使用 Worker 静态密钥的 P-521 交换（`es`） | 使用 Worker 的静态 ML-KEM-1024 密钥进行封装，以及对握手哈希进行 SLH-DSA-SHAKE-256f（FIPS 205）签名 |
| 消息加密 | ChaCha20-Poly1305 | |
| 哈希与密钥派生 | BLAKE2b | |

密码套件的标识为 `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`。握手将两个 P-521 共享秘密和两个 ML-KEM 共享秘密混入会话密钥。来自 P-521 的输入是原始的共享 x 坐标（66 字节）。

### 握手记录（transcript）涵盖的内容 {#what-the-transcript-covers}

握手哈希涵盖以下值，因此其中任何一个值发生更改，都会导致握手失败：

- 密码套件的标识
- 包含模式 ID 和确切 Worker ID 的前言（prologue）
- Worker 的三个静态公钥
- 每条握手消息

Worker 在单独的签名域中对该哈希进行签名。客户端在使用会话之前会验证该签名。此后的每一帧都会对其通道 ID 和标志位进行认证。

### 帧中可见的内容 {#what-a-frame-shows}

Hub 会读取每个帧的两个部分：通道 ID，以及一个标志位，用于标记被拆分的消息的各个部分。Hub 需要它们来转发帧，并限制消息的大小。

关联 ID 用于将请求与其响应对应起来，它位于加密部分中。因此，Hub 无法看出哪个响应对应哪个请求。但它仍能看到每个帧的大小和时间。

### 模式 {#mode}

`post-quantum` 是唯一的模式，也是默认模式。客户端在消息 1 的前四个字节中发送模式 ID（大端序），Worker 必须返回相同的 ID。如果 ID 缺失、未知或不一致，握手就会终止。协议不会回退到较弱的模式。

对应的设置是 `encryption_mode`，在命令行中则为 `--encryption-mode`。`pq` 和 `post_quantum` 是该设置接受的其他写法。使用任何其他值都会导致启动中止。

### 调用方的身份 {#the-identity-of-the-caller}

握手不会验证客户端的身份。Hub 会验证调用方的身份，并将调用方的用户 ID 和权限告知 Worker。Worker 以该身份执行通道上的每个请求。正因如此，加密[无法在 Hub 被攻陷时保护您](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from)。

## 通道的限制 {#limits-of-a-channel}

| 属性 | 值 | 影响 |
| --- | --- | --- |
| 单个帧中的消息字节数 | 65,511 字节 | LeapMux 会将更大的消息拆分为多个帧。 |
| 使用同一密钥的消息数，软限制 | 2³¹ − 1 | 客户端会更换密钥。 |
| 使用同一密钥的消息数，硬限制 | 2³² − 1 | 加密和解密会失败。 |
| 密钥的存续时间 | 1 小时 | 客户端会更换密钥。 |
| 密钥的存续时间，硬限制 | 70 分钟 | 客户端会关闭通道，并开始新的握手。 |
| 两次更换密钥之间的最短间隔 | 50 分钟 | Worker 会拒绝未满此间隔的请求，除非已达到消息数的软限制。 |
| 无法解密的帧 | | 检测到该帧的一方会关闭通道。 |
| 单条消息 | 默认 16 MiB，最大 64 MiB（`max_message_size_bytes`），另加 64 KiB 用于消息的外层封装（envelope） | Hub 无需解密即可强制执行此大小限制。 |

对于每个通道的每个方向，Hub 同一时间只允许一条拆分的消息。如果通道 ID 已在使用中，Worker 会在执行任何开销较大的后量子运算之前拒绝该 ID。

## 在通道使用期间更换密钥 {#replacing-the-key-of-a-live-channel}

客户端更换密钥时不会关闭通道，因此聊天、终端和隧道会继续运行。

- 每次更换都会将三个新的共享秘密混入当前密钥：两个临时密钥之间的 P-521 协商、使用 Worker 的静态 ML-KEM-1024 密钥进行的封装，以及临时 ML-KEM-1024 交换。
- 每个方向都通过两个 HKDF 步骤派生自己的下一个密钥。
- 接收方会将上一个密钥保留 10 秒，用于处理仍在传输途中的帧。
- 当前密钥会对更换过程进行认证。仅获知当前密钥并进行监听的攻击者，无法计算出下一个密钥。获知当前密钥并且还能篡改流量的攻击者，可以伪造密钥更换。

在使用期间、通道空闲时以及电脑唤醒后，客户端都会检查密钥的存续时间。凭据失效时，仍会[关闭通道](/docs/security/end-access/)。

## 传输途中的更改 {#a-change-on-its-way}

用户的每个 Worker 都保存工作空间的标题和[共享记忆](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)。更改其中任一内容的 Worker 会加密该更改，Hub 会存储加密后的更改，直到其他每个 Worker 都已读取，通常最多存储 {{< duration account-store-retention >}}。这些 Worker 之间没有通道，因此这种加密采用单独的格式。它由两部分组成：

- **`LMXC`** 包含一项更改，或者包含完整副本中的一页，供正在等待副本的 Worker 使用。
- **`LMXS`** 包含供某一个 Worker 使用的 `LMXC` 密钥。写入更改的 Worker 会为该用户的每个 Worker 各生成一份。

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| 头部 | `LMXC` 和版本号 1 | `LMXS`、版本号 1、一个临时 P-521 密钥，以及一个 ML-KEM-1024 密文 |
| 加密 | ChaCha20-Poly1305，使用 32 字节的随机密钥，每个密钥加密一项更改或一份副本 | ChaCha20-Poly1305，使用由 HKDF（BLAKE2b）从 P-521 共享秘密和 ML-KEM 共享秘密派生的密钥 |
| Nonce | 8 个零字节和页码。更改的页码为 0。 | 12 个零字节，因为每个密钥只加密一段文本 |
| 关联数据 | 头部、用户 ID、用途、更改或副本的 ID，以及页码 | 头部、接收方公钥的 SHA-256 摘要、接收方的 Worker ID、用途，以及更改或副本的 ID |
| 大小 | 从 1 KiB 到 2 MiB 的 2 的幂中，能够容纳内容的最小值。其余部分用零填充。 | 始终为 1,754 字节 |

用途为 `account-change` 或 `account-copy`，因此副本中的一页绝不会被当作更改来解密。从 `LMXC` 的大小中，Hub 只能得知它属于哪个大小档位。

与通道相比，这种加密提供的保护较弱，体现在以下三个方面：

- **首次接触时没有任何证明。**\ Worker 首次接触另一个 Worker 时，会直接接受 Hub 公布的密钥。而客户端在打开通道时，至少会收到密钥所有者的签名，以及对其 Ping 的响应。
- **没有前向保密性。**\ 如果有人保存了流量或 Hub 的备份，之后又获得了某个 Worker 的 `credentials.json` 文件，就可以读取为该 Worker 加密的每项更改和每份副本。
- **无法证明更改由哪个 Worker 写入。**\ 如果有人持有某个 Worker 的 Hub 凭据，但没有其私钥，就可以执行以下操作：获取加密的更改及其 ID（但无法获取其内容），写入任何 Worker 都无法解密的更改，发送任何 Worker 都无法使用的副本，以及迫使各个 Worker 重新建立更改的顺序。

## Worker 的密钥 {#the-keys-of-a-worker}

`leapmux daemon worker register` 会在 Worker 所在的机器上创建三个静态密钥对。LeapMux 不会将私钥发送到其他机器。私钥以未加密的形式保存在 [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker) 中。

Hub 会将公钥与 Worker ID 永久绑定，并拒绝使用其他密钥的连接。因此，Worker 无法更改其密钥。使用新密钥需要重新注册，而重新注册会创建新的 Worker ID。

如果只窃取了 Worker 的 Hub 凭据而没有获得私钥，则无法响应握手。但该凭据仍然可以用于执行以下操作，因此请保护好该文件：

- 获取能以 Worker 所有者的身份执行操作的委派令牌，以及使这些令牌失效。
- 替换 Worker 的当前连接，从而使 Worker 离线。
- 取消注册该 Worker。
- 读取该 Worker 的标签页 ID，并移除这些标签页。
- 干扰该用户[传输途中的更改](#a-change-on-its-way)。

如果注册过程中断，Worker 可以稍后完成注册。为此，它必须使用私钥对质询（challenge）进行签名，然后会获得新的 Hub 凭据。

### 公钥的格式 {#format-of-the-public-key}

完整公钥是以下各部分按此顺序组成的小写十六进制文本：

| 组成部分 | 大小 |
| --- | --- |
| P-521 点，未压缩（SEC 1） | 133 字节 |
| ML-KEM-1024 封装密钥 | 1,568 字节 |
| SLH-DSA-SHAKE-256f 公钥 | 64 字节 |

简短形式是这些字节的 SHA-256 摘要，以 64 个十六进制字符表示。`leapmux daemon worker status` 会在 `Key SHA-256` 行中显示该摘要。Worker 的日志会在 `worker initialized` 记录中以 `public_key_hex` 和 `key_sha256` 显示这两种形式。

### 客户端保存密钥的位置 {#where-clients-remember-the-keys}

首次连接时，客户端在签名验证和 Ping 成功之后信任 Worker 的密钥，并将其保存。这就是首次使用即信任（TOFU）。此时，只有 Hub 声明这些密钥属于该 Worker，客户端无法核实。此后，如果密钥不一致，客户端就不会连接。

| 客户端 | 位置 | 密钥不一致时的处理方式 |
| --- | --- | --- |
| 浏览器和 LeapMux Desktop | 浏览器数据库 `leapmux-trust`，每个账户相互独立。条目在 1 年未使用后失效。 | 应用会显示两个密钥并询问您。 |
| `leapmux` 命令 | 该命令状态目录中的 `pins.json`，每个 Hub 一个 | 命令会停止并输出新的摘要。 |
| 连接到另一个 Worker 或向其发送更改的 Worker | 该 Worker 状态目录中的 `cross-worker-pins.json` | 连接会失败，并给出新的摘要。另一个 Worker 不会收到更改。 |

桌面应用的隧道使用应用保存的密钥。隧道会一直使用启动时的密钥，如果 Hub 公布了其他密钥，隧道就会停止。

有关比较已更改的密钥以及移除已保存密钥的步骤，请参阅[您的机器（Worker）](/docs/machines/workers/)。

## 实现的一致性 {#conformance}

Go 实现（Worker 和 `leapmux` 命令）与 TypeScript 实现（浏览器和 LeapMux Desktop）针对握手记录、密钥派生和密钥更换运行相同的测试向量。

## 相关页面 {#related}

- [信任模型](/docs/security/trust-model/)：说明该通道保护哪些内容，以及不保护哪些内容。
- [加密与数据](/docs/security/encryption-and-data/)：介绍 Hub 数据库的加密。
