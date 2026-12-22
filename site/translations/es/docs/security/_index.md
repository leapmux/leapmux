---
title: "Seguridad"
description: "Qué puede ver y qué no un servidor de LeapMux, cómo funcionan el inicio de sesión y los tokens, dónde está cada secreto y qué hacer si roban un dispositivo."
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

Estas páginas están dirigidas a quien administra un Hub y a quien evalúa su seguridad. Si usa LeapMux en un solo equipo, lea únicamente [Modo Solo](/docs/security/trust-model/#solo-mode).

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="Modelo de confianza" icon="shield-check" subtitle="Qué puede ver y qué no puede ver el Hub, y frente a qué no protege el cifrado." >}}
  {{< card link="/docs/security/authentication/" title="Inicio de sesión y elevación de privilegios" icon="key" subtitle="Quién puede iniciar sesión, por qué LeapMux vuelve a pedir la contraseña y cuánto dura el acceso." >}}
  {{< card link="/docs/security/end-access/" title="Revocar el acceso" icon="shield-exclamation" subtitle="Qué hacer después de un robo y cómo revocar un tipo de acceso." >}}
  {{< card link="/docs/security/encryption-and-data/" title="Cifrado y datos" icon="database" subtitle="Todos los archivos y tablas con datos, cómo se protegen y cómo rotar las claves." >}}
  {{< card link="/docs/security/cryptography/" title="Criptografía" icon="lock-closed" subtitle="El handshake, los algoritmos, los límites y los formatos de clave del canal cifrado." >}}
{{< /cards >}}

Para informar de una vulnerabilidad, siga la [política de seguridad](https://github.com/leapmux/leapmux/blob/main/SECURITY.md). No abra una incidencia pública.
