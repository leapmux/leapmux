---
title: "Criptografía"
description: "Para revisores: el handshake Noise_NK poscuántico entre la aplicación y un Worker, sus algoritmos y límites, y el sellado de un cambio en tránsito."
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

Esta página especifica el canal cifrado entre un cliente y un Worker, y el sellado (el cifrado para un destinatario concreto) de los [cambios que un Worker envía a los demás](#a-change-on-its-way). Está dirigida a quien revisa el protocolo. Para saber qué protege el canal en la práctica, lea primero la página [Modelo de confianza](/docs/security/trust-model/).

Un cliente es un navegador, LeapMux Desktop, el comando `leapmux` u otro Worker. El cliente es el iniciador, y el Worker es el respondedor.

## El handshake {#the-handshake}

LeapMux usa un handshake `Noise_NK` híbrido poscuántico. `NK` significa que el iniciador es anónimo y que conoce la clave estática del respondedor. Quien solo captura el tráfico debe romper tanto P-521 como ML-KEM-1024 para leerlo.

```mermaid
sequenceDiagram
    participant C as Cliente
    participant H as Hub (retransmisión)
    participant W as Worker

    C->>H: 1. Pedir las claves públicas y el modo del Worker
    H-->>C: Claves (P-521, ML-KEM-1024, SLH-DSA) y modo
    Note over C: Comparar las claves con las guardadas
    C->>H: 2. OpenChannel (modo, mensaje 1)
    Note over H: Autenticar al autor de la llamada
    H->>W: ID de usuario del autor de la llamada, mensaje 1
    W-->>H: Modo, mensaje 2 firmado
    H-->>C: ID de usuario, mensaje 2
    Note over C,W: Ambas partes tienen las claves de sesión
    C->>W: 3. Ping cifrado a través del WebSocket
    W-->>C: Pong cifrado
    Note over C: En el primer contacto, guardar las claves del Worker
```

Los pasos 1 y 2 son llamadas al Hub mediante HTTPS. Después de ellos, el canal funciona a través del WebSocket `/ws/channel`. El cliente usa el canal solo después de que el Ping se complete correctamente. El Ping demuestra que el Worker tiene las claves correspondientes.

### Algoritmos {#algorithms}

| Finalidad | Clásico | Poscuántico |
| --- | --- | --- |
| Acuerdo de claves con confidencialidad directa (forward secrecy) | P-521 ECDH, claves efímeras | ML-KEM-1024 (FIPS 203), clave efímera |
| Autenticación del Worker | Intercambio P-521 con la clave estática del Worker (`es`) | Encapsulación con la clave estática ML-KEM-1024 del Worker y una firma SLH-DSA-SHAKE-256f (FIPS 205) sobre el hash del handshake |
| Cifrado de los mensajes | ChaCha20-Poly1305 | |
| Hash y derivación de claves | BLAKE2b | |

La etiqueta de la suite es `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`. El handshake mezcla dos secretos de P-521 y dos secretos de ML-KEM en las claves de sesión. La entrada procedente de P-521 es la coordenada x compartida sin procesar (66 bytes).

### Qué abarca la transcripción del handshake {#what-the-transcript-covers}

El hash del handshake abarca estos valores, por lo que un cambio en uno de ellos hace que el handshake falle:

- La etiqueta de la suite
- Un prólogo con el ID del modo y el ID exacto del Worker
- Las tres claves públicas estáticas del Worker
- Todos los mensajes del handshake

El Worker firma este hash en un dominio de firma independiente. El cliente verifica la firma antes de usar la sesión. Cada trama posterior autentica su ID de canal y sus indicadores (flags).

### Qué revela una trama {#what-a-frame-shows}

El Hub lee dos elementos de cada trama: el ID de canal y un indicador que marca las partes de un mensaje dividido. Los necesita para retransmitir la trama y para limitar el tamaño de un mensaje.

El ID de correlación, que vincula una solicitud con su respuesta, está dentro de la parte cifrada. Por lo tanto, el Hub no puede ver qué respuesta corresponde a cada solicitud. Sin embargo, sí ve el tamaño y la hora de cada trama.

### Modo {#mode}

`post-quantum` es el único modo, y el predeterminado. El cliente envía el ID del modo en los primeros cuatro bytes del mensaje 1 (big-endian), y el Worker debe devolver el mismo ID. Un ID ausente, desconocido o distinto pone fin al handshake. No se recurre a ningún modo más débil.

El ajuste es `encryption_mode`, o `--encryption-mode` en la línea de comandos. Acepta `pq` y `post_quantum` como otras grafías. Cualquier otro valor impide el inicio.

### La identidad del autor de la llamada {#the-identity-of-the-caller}

El handshake no autentica al cliente. El Hub autentica al autor de la llamada y comunica su ID de usuario y sus permisos al Worker. El Worker ejecuta todas las solicitudes del canal con esta identidad. Por eso, el cifrado [no ofrece protección frente a un Hub comprometido](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## Límites de un canal {#limits-of-a-channel}

| Propiedad | Valor | Efecto |
| --- | --- | --- |
| Bytes de un mensaje en una trama | 65 511 bytes | LeapMux divide un mensaje más grande en varias tramas. |
| Mensajes con una misma clave, límite flexible | 2³¹ − 1 | El cliente reemplaza la clave. |
| Mensajes con una misma clave, límite estricto | 2³² − 1 | El cifrado y el descifrado fallan. |
| Antigüedad de una clave | 1 hora | El cliente reemplaza la clave. |
| Antigüedad de una clave, límite estricto | 70 minutos | El cliente cierra el canal e inicia un nuevo handshake. |
| Tiempo mínimo entre dos reemplazos de clave | 50 minutos | El Worker rechaza una solicitud anterior a ese plazo, a menos que se haya alcanzado el límite flexible de mensajes. |
| Una trama que no se puede descifrar | | La parte que la detecta cierra el canal. |
| Un mensaje | 16 MiB de forma predeterminada, 64 MiB como máximo (`max_message_size_bytes`), más 64 KiB para el sobre | El Hub aplica este límite de tamaño sin descifrar el mensaje. |

El Hub permite un solo mensaje dividido a la vez por cada canal y sentido. Antes de realizar cualquier operación poscuántica costosa, un Worker rechaza un ID de canal que ya está en uso.

## Reemplazar la clave de un canal activo {#replacing-the-key-of-a-live-channel}

El cliente reemplaza la clave sin cerrar el canal, por lo que los chats, las terminales y los túneles continúan.

- Cada reemplazo mezcla tres secretos nuevos en la clave actual: un acuerdo P-521 entre dos claves efímeras, una encapsulación con la clave estática ML-KEM-1024 del Worker y un intercambio ML-KEM-1024 efímero.
- Cada sentido deriva su siguiente clave con dos pasos de HKDF.
- El receptor conserva la clave anterior durante 10 segundos, para las tramas que todavía están en camino.
- La clave actual autentica el reemplazo. Quien solo conoce la clave actual y escucha el tráfico no puede calcular la clave siguiente. Quien conoce la clave actual y además puede modificar el tráfico puede falsificar un reemplazo.

Un cliente comprueba la antigüedad de la clave durante el uso, mientras el canal está inactivo y después de que el equipo salga de la suspensión. Aun así, el fin de una credencial [cierra el canal](/docs/security/end-access/).

## Un cambio en tránsito {#a-change-on-its-way}

Cada Worker de un usuario contiene los títulos de los espacios de trabajo y la [memoria compartida](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). El Worker que modifica alguno de estos datos sella el cambio, y el Hub lo almacena hasta que todos los demás Workers lo hayan leído, normalmente durante {{< duration account-store-retention >}} como máximo. Entre estos Workers no existe ningún canal, por lo que este sellado tiene un formato propio. Consta de dos partes:

- **`LMXC`** contiene el cambio, o una página de una copia completa para un Worker que espera esa copia.
- **`LMXS`** contiene la clave de un `LMXC` para un solo Worker. El Worker que escribe crea uno para cada Worker del usuario.

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| Encabezado | `LMXC` y la versión 1 | `LMXS`, la versión 1, una clave P-521 efímera y un texto cifrado ML-KEM-1024 |
| Cifrado | ChaCha20-Poly1305 con una clave aleatoria de 32 bytes, que sella un solo cambio o una sola copia | ChaCha20-Poly1305 con una clave que HKDF (BLAKE2b) deriva del secreto P-521 y del secreto ML-KEM |
| Nonce | 8 bytes con valor cero y el número de la página. En un cambio, ese número es 0. | 12 bytes con valor cero, porque cada clave sella un solo texto |
| Datos asociados | El encabezado, el ID de usuario, la finalidad, el ID del cambio o de la copia y el número de la página | El encabezado, el resumen criptográfico SHA-256 de las claves públicas del destinatario, su ID de Worker, la finalidad y el ID del cambio o de la copia |
| Tamaño | La potencia de dos más pequeña, de 1 KiB a 2 MiB, en la que cabe el contenido. El resto se rellena con ceros. | Siempre 1754 bytes |

La finalidad es `account-change` o `account-copy`, por lo que una página de una copia nunca se abre como si fuera un cambio. El tamaño de un `LMXC` revela al Hub solo una clase de tamaño.

Este sellado protege menos que el canal en tres aspectos:

- **El primer contacto no aporta ninguna prueba.** Un Worker acepta la clave de otro Worker en el primer contacto, tal como la anuncia el Hub. Un cliente que abre un canal recibe al menos una firma del propietario de la clave y una respuesta a su Ping.
- **No tiene confidencialidad directa (forward secrecy).** Quien conserve el tráfico o una copia de seguridad del Hub y más adelante obtenga el archivo `credentials.json` de un Worker puede leer todos los cambios y todas las copias que se sellaron para ese Worker.
- **Nada demuestra qué Worker escribió un cambio.** Quien tenga la credencial del Hub de un Worker, pero no sus claves privadas, puede hacer lo siguiente: obtener los cambios sellados y sus ID (pero no su contenido), escribir cambios que ningún Worker puede abrir, enviar copias que ningún Worker puede usar y obligar a los Workers a reconstruir el orden de los cambios.

## Las claves de un Worker {#the-keys-of-a-worker}

`leapmux daemon worker register` crea los tres pares de claves estáticas en la máquina del Worker. LeapMux no envía las claves privadas a otra máquina. Están en [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker), sin cifrar.

El Hub vincula de forma permanente las claves públicas al ID del Worker y rechaza una conexión con otras claves. Por lo tanto, un Worker no puede cambiar sus claves. Las claves nuevas requieren un nuevo registro, que crea un nuevo ID de Worker.

Una credencial del Hub robada a un Worker, sin las claves privadas, no permite responder a un handshake. Sin embargo, sí permite estas acciones, así que proteja el archivo:

- Obtener tokens de delegación, que actúan en nombre del propietario del Worker, y revocarlos.
- Reemplazar la conexión activa del Worker, lo que deja al Worker sin conexión.
- Anular el registro del Worker.
- Leer los ID de las pestañas del Worker y eliminar esas pestañas.
- Interferir en los [cambios en tránsito](#a-change-on-its-way) del usuario.

Si un registro se interrumpe, el Worker puede completarlo más tarde. Para ello, debe firmar un desafío con su clave privada. Después, recibe una nueva credencial del Hub.

### Formato de la clave pública {#format-of-the-public-key}

La clave pública completa es el texto hexadecimal en minúsculas de estas partes, en este orden:

| Parte | Tamaño |
| --- | --- |
| Punto P-521, sin comprimir (SEC 1) | 133 bytes |
| Clave de encapsulación ML-KEM-1024 | 1568 bytes |
| Clave pública SLH-DSA-SHAKE-256f | 64 bytes |

La forma corta es el resumen criptográfico SHA-256 de estos bytes, en 64 dígitos hexadecimales. `leapmux daemon worker status` muestra el resumen en la línea `Key SHA-256`. El log del Worker muestra ambas formas en la entrada `worker initialized`, como `public_key_hex` y `key_sha256`.

### Dónde guardan las claves los clientes {#where-clients-remember-the-keys}

Un cliente confía en las claves de un Worker en el primer contacto, después de que la firma y el Ping se comprueben correctamente, y las guarda. Esto es la confianza en el primer uso (TOFU, por “trust on first use”). En ese momento, solo el Hub afirma que las claves pertenecen al Worker, y el cliente no puede comprobarlo. Más adelante, el cliente no se conecta cuando las claves son distintas.

| Cliente | Lugar | Qué ocurre cuando la clave es distinta |
| --- | --- | --- |
| Navegador y LeapMux Desktop | La base de datos `leapmux-trust` del navegador, separada para cada cuenta. Las entradas caducan después de un año sin uso. | La aplicación muestra ambas claves y le pregunta. |
| Comando `leapmux` | `pins.json`, uno por cada Hub, en el directorio de estado del comando | El comando se detiene y muestra el nuevo resumen criptográfico. |
| Un Worker que se conecta a otro Worker o que le envía un cambio | `cross-worker-pins.json` en el directorio de estado del Worker | La conexión falla e indica el nuevo resumen criptográfico. El otro Worker no recibe ningún cambio. |

Un túnel de la aplicación de escritorio usa las claves de la aplicación. Conserva la clave con la que se inició y se detiene cuando el Hub anuncia otra.

La página [Sus máquinas (Workers)](/docs/machines/workers/) contiene los pasos para comparar una clave que ha cambiado y para eliminar una clave guardada.

## Conformidad {#conformance}

La implementación en Go (Worker y comando `leapmux`) y la implementación en TypeScript (navegador y LeapMux Desktop) ejecutan los mismos vectores de prueba para la transcripción, la derivación de claves y el reemplazo de claves.

## Páginas relacionadas {#related}

- La página [Modelo de confianza](/docs/security/trust-model/) indica qué protege el canal y qué no.
- La página [Cifrado y datos](/docs/security/encryption-and-data/) describe el cifrado de la base de datos del Hub.
