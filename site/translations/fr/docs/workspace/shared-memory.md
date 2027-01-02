---
title: "Mémoire partagée et rôles"
description: "Donnez une même mémoire aux agents de tous les fournisseurs : enregistrez des faits, examinez leurs modifications, attribuez des rôles et importez vos notes."
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

La mémoire partagée contient des faits et des instructions que tous les agents lisent dans LeapMux, quel que soit leur fournisseur. Cette page explique comment l’activer, comment gérer ses entrées et où LeapMux les conserve.

Une **entrée** est un fait, comme « La base de données de test a besoin du port 5433 ». Les agents enregistrent la plupart des entrées, et vous pouvez ajouter les vôtres. Les **instructions** sont les règles que vous approuvez ou écrivez, comme « Ne jamais pousser vers main ».

## Activer la mémoire partagée {#turn-the-shared-memory-on}

La mémoire partagée est désactivée pour un nouveau compte.

1. Ouvrez **Preferences → Memory**.
2. Activez **Shared memory**.

L’interrupteur indique ce qui change :

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days. (Les agents que LeapMux démarre partagent une même mémoire. Tant qu’elle est activée, Claude Code, Codex et Muse Code démarrent dans LeapMux sans leur propre mémoire. En dehors de LeapMux, rien ne change. Pour un agent déjà en cours d’exécution, le changement de sa propre mémoire prend effet à son prochain démarrage. Les modifications à fort impact effectuées par les agents apparaissent dans Onglets qui requièrent votre attention, et chaque modification reste récupérable pendant 30 jours.)

Tous les autres agents conservent leurs paramètres. Par exemple, si vous avez activé la mémoire de Grok Build ou d’Oh My Pi, elle reste activée dans LeapMux aussi.

Si vous désactivez la mémoire partagée par la suite, LeapMux conserve ses entrées.

{{< screenshot src="memory-preferences" alt="La section Memory avec l’interrupteur Shared memory, l’importation et les machines qui conservent la mémoire" caption="Preferences → Memory." >}}

## Consulter et modifier les entrées {#read-and-change-the-entries}

Ouvrez le menu **`⋯`** à côté de **Workspaces**, et choisissez **Memory…**. Vous pouvez aussi choisir **Open Memory** dans la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Les portées de la mémoire à gauche, et les instructions et les entrées d’un dépôt à droite" caption="Les entrées d’un dépôt." >}}

LeapMux ouvre **Memory** dans un onglet. Placez cet onglet à côté d’une discussion ou d’un fichier pour comparer les instructions au travail effectué. Vous pouvez y consulter l’historique d’une entrée, modifier un rôle ou examiner une importation. Chaque espace de travail peut afficher une entrée différente de la même mémoire partagée. Si LeapMux ne peut pas ouvrir d’onglet, il ouvre une boîte de dialogue.

La liste à gauche affiche les portées. La **portée** (level) d’une entrée détermine quels agents la reçoivent :

| Portée | Agents qui reçoivent l’entrée |
| --- | --- |
| **You** | Tous les agents, sur toutes les machines |
| Un dépôt | Tous les agents qui travaillent dans ce dépôt, sur chacune de vos machines |
| Un espace de travail | Tous les agents de cet espace de travail |
| Un rôle | Tous les agents qui ont ce [rôle](#give-an-agent-a-role) |

Lorsque deux entrées se contredisent, LeapMux demande à l’agent de suivre la plus spécifique : d’abord celle de l’espace de travail, puis celle du rôle, celle du dépôt et enfin celle de **You**. `AGENTS.md` l’emporte sur une entrée sans la mention **Confirmed**.

Les portées servent à organiser la mémoire. Elles n’isolent pas vos agents les uns des autres : un agent qui peut exécuter des commandes peut aussi lire et modifier les entrées d’un autre dépôt. Vous pouvez annuler chaque modification pendant {{< duration account-store-retention >}}.

- **Add Entry** ajoute une entrée à la portée affichée.
- **Edit** modifie une entrée. La mention **Confirmed** indique alors que vous avez approuvé son texte. Le champ de texte fonctionne comme le composer de la discussion, mais `Enter` y commence toujours une nouvelle ligne. Appuyez sur `⌘Enter` / `Ctrl+Enter` pour enregistrer.
- **Move To** déplace une entrée vers une autre portée. Sélectionnez plusieurs entrées pour les déplacer ensemble.
- **Undo** annule la dernière modification d’une entrée qui porte la mention **New**. Un agent a effectué cette modification depuis votre dernière consultation de la mémoire.
- **History…** affiche les versions antérieures, et l’auteur de chacune d’elles.
- **Deleted**, à la fin de la liste, contient les entrées que vous pouvez restaurer.

LeapMux conserve les entrées supprimées et les versions antérieures pendant {{< duration account-store-retention >}}. Une portée contient au maximum 500 entrées, et une entrée contient au maximum 4 096 octets de texte.

Lorsqu’une entrée est longue, les autres agents n’en voient souvent que le titre et la première phrase. Indiquez donc l’information importante dans les deux. Ces agents voient aussi la date à laquelle l’entrée a été écrite ou confirmée pour la dernière fois, ainsi que la branche sur laquelle un agent l’a écrite, tant que cette branche n’est pas fusionnée. Une note importée conserve la date à laquelle son programme l’a écrite.

Un agent en cours d’exécution reçoit une modification avec le prochain message qui lui parvient. Dans [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session), la ligne **Memory** indique ce dont il dispose actuellement.

## Examiner ce que les agents modifient {#review-what-agents-change}

Les modifications apportées par les agents à la mémoire partagée, aux rôles, aux instructions, aux paramètres de la mémoire et aux paramètres par défaut au démarrage s’appliquent immédiatement, et les versions antérieures restent récupérables pendant {{< duration account-store-retention >}}. LeapMux refuse toujours un texte lorsqu’il y reconnaît un mot de passe, un jeton ou une clé, et il supprime les caractères invisibles afin que vous et vos agents lisiez le même texte.

Les entrées courantes non confirmées de portée **Repository** ou **Workspace** affichent la mention **New** et un bouton **Undo** en un clic dans **Memory…**. Les modifications à fort impact publient une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) :

- **Rôles, instructions, paramètres de la mémoire et paramètres par défaut au démarrage :** chaque création, modification ou suppression effectuée par un agent publie une carte, même lorsque la mémoire partagée est désactivée.
- **Entrées à fort impact :** chaque modification effectuée par un agent sur une entrée **You**, une entrée **Role** ou une entrée **Confirmed**, un déplacement vers **You** ou vers un **Role**, une suppression ou un déplacement lié au nettoyage d’une branche supprimée, ou toute modification ultérieure d’une entrée qui dispose déjà d’une carte active.

{{< screenshot src="memory-question" alt="Une carte d’examen New Entry: Token rotation dans Tabs That Need You avec les boutons Review…, Snooze, Dismiss et Delete" caption="Les modifications à fort impact effectuées par un agent publient une carte d’examen dans Tabs That Need You." >}}

Chaque carte dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) vous permet d’agir sans interrompre l’agent :

- **Review…** ouvre une boîte de dialogue affichant l’état actuel, les modifications cumulées depuis la version 1 et chaque version antérieure avec son propre bouton **Restore**. Utilisez **Show Source** pour consulter le code source Markdown des instructions. Cliquez sur **Acknowledge** pour conserver l’état actuel et fermer la carte.
- **Restore** (ou **Restore…** lorsqu’il existe plusieurs versions antérieures) revient à une version antérieure de l’élément. Restaurer un **Deleted Role** rétablit à la fois le rôle et toutes les entrées supprimées avec lui (sans toucher aux entrées que vous avez déjà restaurées ou déplacées ailleurs).
- **Delete** supprime une entrée ou un rôle nouvellement créé. Pour un nouveau rôle qui possède déjà des entrées ou a reçu des modifications ultérieures, **Delete** ouvre d’abord la boîte de dialogue d’examen afin que rien ne soit perdu à votre insu.
- **Snooze** masque la carte pendant 30 minutes, 2 heures ou jusqu’au lendemain à 9 h 00, et **×** (Dismiss) retire la carte tout en conservant l’état actuel. Vous seul pouvez retirer ou reporter une carte, associer des dépôts ou importer des notes.

{{< screenshot src="role-approval-dialog" alt="La boîte de dialogue d’examen d’un rôle Reviewer modifié, affichant l’avertissement Bypass, les champs actuels du rôle, Changes since version 1, Earlier versions avec des boutons Restore par version, et Acknowledge." caption="Dans Review…, un rôle modifié affiche l’avertissement Bypass, les diffs cumulés et un bouton Restore pour chaque version." >}}

Depuis la ligne de commande, exécutez `leapmux memory notices` pour répertorier les cartes d’examen actives, `leapmux memory notices <notice>` pour examiner les diffs et les versions antérieures, `leapmux memory revert <notice>` ou `leapmux role restore <role>` pour restaurer une version antérieure, `leapmux role list --deleted` pour afficher les rôles supprimés récupérables, et `leapmux memory dismiss <notice>` ou `leapmux memory snooze <notice>` pour retirer ou reporter une carte.

## Attribuer un rôle à un agent {#give-an-agent-a-role}

Un rôle est un type de mission que vous définissez une seule fois, comme « Reviewer » (relecteur). Il contient des instructions, une description facultative **When to use it** et une liste ordonnée d’agents sous **Starts with**. Tous les agents qui ont ce rôle reçoivent ses instructions et ses entrées.

1. Ouvrez la mémoire, et choisissez **New Role…** dans la liste à gauche.
2. Saisissez **Name**, une description facultative **When to use it** et **Instructions**.
3. Sous **Starts with**, choisissez un programme, un modèle, un niveau d’effort et des autorisations, ou laissez un choix sur **Not set** afin que le lanceur utilise vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) ou son propre dernier choix.
4. Dans le lanceur, cliquez sur **No Role** au-dessus de la zone de saisie, et choisissez le rôle.

{{< screenshot src="role-dialog" alt="Le formulaire Edit Role avec Name, When to use it, Instructions et les agents sous Starts with" caption="Edit Role : nom, quand l’utiliser, instructions et liste ordonnée des agents sous Starts with." >}}

Le lanceur reprend les choix définis dans le rôle. Pour attribuer un autre rôle à un agent en cours d’exécution, faites un clic droit sur son onglet, et choisissez **Role**. L’agent reçoit les nouvelles instructions avec le prochain message qui lui parvient, mais il conserve son programme et son modèle.

Un rôle fonctionne aussi lorsque la mémoire partagée est désactivée. Ses agents reçoivent alors les instructions, mais pas les entrées. Avec une commande, tout agent peut encore lire tous les rôles et leurs instructions, et modifier les rôles, les instructions, les paramètres de la mémoire ou les paramètres par défaut au démarrage ; chaque modification publie une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/).

Pour obtenir un avis indépendant, vous pouvez aussi [démarrer un nouvel agent sans la mémoire de l’espace de travail](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

### Attribuer plusieurs agents à un rôle {#give-a-role-several-agents}

Un rôle peut répertorier jusqu’à 10 agents sous **Starts with**, par ordre de priorité.

- Cliquez sur **Add Agent** pour ajouter une autre ligne, et réorganisez les lignes à l’aide de la poignée de déplacement ou des commandes **Move Up** et **Move Down** dans le menu **`⋯`**.
- Ouvrez le menu **`⋯`** d’une ligne pour définir **More Agent Options**, limiter les **Machines** qui peuvent exécuter cet agent (noms exacts ou motifs avec `*` et `?`), ou limiter **Systems** à macOS, Linux ou Windows.
- Lorsque vous ouvrez un seul agent avec ce rôle, LeapMux sélectionne le premier agent de la liste qui est installé et autorisé sur cette machine. Dans le lanceur, ouvrez le menu des rôles et sélectionnez un élément sous **Agents of** `<role>` pour choisir un autre agent du rôle.
- Pour un rôle du compte, si chaque agent du rôle n’autorise qu’une seule machine précise, le lanceur sélectionne cette machine automatiquement. Les rôles de dépôt ne modifient pas la machine sélectionnée.
- Les Agent Skills comme [`/leapmux-review` et `/leapmux-council`](/docs/cli/agent-skills/) lisent **When to use it** et peuvent ouvrir dans l’ordre plusieurs agents prêts issus du même rôle.

### Partager des rôles dans un dépôt {#share-roles-in-a-repository}

Placez `.leapmux/conf/roles.yaml` à la racine d’un checkout Git pour partager des rôles avec votre équipe :

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **Dossier pris en compte :** LeapMux lit `.leapmux/conf/roles.yaml` depuis le dossier de travail de l’agent avant de créer un nouveau worktree ou une nouvelle branche. Les dossiers situés hors de Git et les dossiers Scratch n’ont pas de rôles de dépôt.
- **Même nom aux deux endroits :** si vous avez aussi dans votre compte un rôle portant le même nom (sans tenir compte de la casse), votre rôle l’emporte lorsque vous désignez le rôle par son nom. Les deux apparaissent dans la liste, et l’ID complet `id:repository:<name>` sélectionne le rôle de dépôt.
- **Aucune mémoire propre :** un rôle de dépôt ne dispose pas de mémoire partagée de portée rôle. Enregistrez plutôt les faits liés au projet avec `--level repository`.
- **Modifications appliquées aux nouveaux agents :** un agent en cours d’exécution conserve les instructions avec lesquelles il a démarré. La modification de `.leapmux/conf/roles.yaml` s’applique aux nouveaux agents ainsi qu’aux agents qui reçoivent le rôle à nouveau.
- **Limites de fichier et erreurs :** le fichier doit être un fichier ordinaire d’au plus 256 ko. Une erreur de syntaxe ou de schéma indique son numéro de ligne sans masquer les rôles de votre compte.

Les rôles de dépôt peuvent définir **Bypass permissions** sans confirmation supplémentaire. Consultez la section [Contenu dont vous n’êtes pas l’auteur](/docs/security/trust-model/#content-that-you-did-not-write) avant d’utiliser des rôles provenant d’un dépôt auquel vous ne faites pas confiance.

## Importer vos notes existantes {#import-the-notes-that-you-have}

Les programmes de nombreux agents conservent leurs propres notes. Les autres agents ne les voient qu’une fois que vous les avez importées.

1. Cliquez sur **Import Memories…** dans **Memory** ou dans **Preferences → Memory**.
2. Choisissez la machine et le programme.
3. Sélectionnez les notes, choisissez une portée pour chacune, et cliquez sur **Import**.

LeapMux ne modifie et ne supprime jamais les fichiers du programme. Lors d’une nouvelle importation, LeapMux reconnaît les notes que vous avez déjà importées.

| Programme | Emplacement de ses notes |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` et `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`, et `.agents/memory/` dans le dépôt |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` dans son dossier `memories` |
| Command Code | `~/.commandcode/taste/`, et `.commandcode/taste/` dans le dépôt |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux ne permet pas d’importer les notes de GitHub Copilot, car ce programme les conserve sur GitHub.

## Nettoyer régulièrement {#tidy-up-regularly}

À mesure que votre mémoire partagée s’enrichit, vous pouvez configurer une automatisation qui passe en revue les entrées, fusionne les doublons, vérifie les faits anciens par rapport à vos dépôts et signale les entrées obsolètes.

1. Ouvrez la mémoire (**`⋯`** à côté de **Workspaces** → **Memory…**).
2. Cliquez sur **Tidy Up Regularly…** dans la barre latérale de **Memory**. Le formulaire **New Automation** s’ouvre prérempli avec le calendrier de nettoyage, l’instruction et les droits.
3. Choisissez la machine, l’agent et le calendrier, puis cliquez sur **Create Automation**.

Pour créer l’automatisation depuis la ligne de commande, exécutez `leapmux memory tidy` (`--dry-run` pour un aperçu).

Fonctionnement d’une automatisation de nettoyage de la mémoire :

- **Ne s’exécute que si suffisamment d’éléments ont changé :** avant une exécution planifiée, LeapMux vérifie qu’au moins 10 entrées ont changé depuis le dernier nettoyage. Avec moins de 10 entrées modifiées, aucune exécution ne démarre.
- **Ce qui publie une carte d’examen :** l’agent de nettoyage modifie ou supprime directement les entrées non confirmées, tandis que les modifications apportées aux entrées confirmées, aux entrées de portée utilisateur, aux entrées de portée rôle ou aux entrées liées à une branche supprimée s’appliquent immédiatement et publient une carte d’examen dans [Onglets qui ont besoin de vous](/docs/workspace/attention/), afin que vous puissiez les examiner ou les restaurer pendant {{< duration account-store-retention >}}.
- **Coût :** chaque exécution démarre une session d’agent de programmation avec votre abonnement ou votre clé API, et lit vos dépôts pour vérifier les faits.
- **Visibilité inter-dépôts :** un même agent de nettoyage voit la mémoire de tous vos dépôts sur cette machine : il peut donc transférer un fait d’un dépôt à un autre.
- **Mettre en pause ou exécuter à la demande :** ouvrez le menu **`⋯`** de l’espace de travail de l’automatisation dans la barre latérale pour choisir **Pause** ou **Run Now**, ou exécutez `leapmux automation pause <automation>` ou `leapmux automation run <automation>` depuis la ligne de commande.

## Intégrer des entrées dans AGENTS.md {#write-entries-into-agentsmd}

Déplacez un fait dans `AGENTS.md` lorsque votre équipe et les agents en dehors de LeapMux en ont aussi besoin.

1. Ouvrez le dépôt dans la mémoire, et cliquez sur **Incorporate into AGENTS.md…**. Le lanceur s’ouvre avec cette tâche et un nouveau worktree.
2. Choisissez l’agent, et cliquez sur **Send**. L’agent écrit dans le fichier les entrées qui sont encore exactes, sur une branche distincte.
3. Relisez la branche, et fusionnez-la.

LeapMux supprime une entrée lorsque la branche par défaut contient son texte. Lorsque la tâche a été lancée par un agent, et non par vous, LeapMux demande d’abord votre accord pour chaque entrée qui porte la mention **Confirmed**. Vous pouvez encore retrouver une entrée supprimée sous **Deleted** pendant {{< duration account-store-retention >}}.

## Où LeapMux conserve la mémoire et les titres {#where-leapmux-keeps-the-memory-and-the-titles}

Chacune de vos machines conserve la totalité de la mémoire partagée et les titres de tous vos espaces de travail, en clair, dans le fichier `worker.db` de son Worker. Le Hub se contente de transmettre les modifications d’une machine aux autres, sous une forme qu’il ne peut pas lire. La page [Modèle de confiance](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indique l’étendue de cette protection.

- **Une machine doit être en ligne.** Sinon, l’application affiche les derniers titres et les dernières entrées qu’elle connaît, et vous ne pouvez pas les modifier.
- **Une nouvelle machine** obtient sa copie auprès d’une autre machine en ligne. En attendant, elle ne peut enregistrer que de nouvelles entrées et les titres des nouveaux espaces de travail. Si vos autres machines n’existent plus, [supprimez-les](/docs/machines/workers/#remove-a-machine). La nouvelle machine continue alors avec ce dont elle dispose.
- **Une machine qui était hors ligne** reçoit les modifications à son retour. Après une absence de plus de {{< duration account-store-retention >}}, elle reçoit une copie complète.
- **Une machine que vous supprimez** conserve sa copie sur son disque et ne reçoit plus aucune modification. S’il s’agissait de votre seule machine, vous perdez la mémoire et les titres, sauf si vous [enregistrez de nouveau cette même machine](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** répertorie les machines, et indique lesquelles sont à jour.

### Conserver une sauvegarde {#keep-a-backup}

Une seconde machine constitue une sauvegarde de l’ensemble. Si vous n’avez qu’une seule machine, effectuez de temps en temps l’une des opérations suivantes :

- **Enregistrez la mémoire dans un fichier.** Choisissez **Export All…** dans le menu **`⋯`** de n’importe quelle portée. Le fichier contient les entrées, les instructions, les rôles et les dépôts associés. Il ne contient ni les versions antérieures, ni les entrées supprimées, ni les titres. Pour le réimporter, cliquez sur **Import Memories…**, et choisissez **Exported File…** dans la liste des programmes.
- **[Sauvegardez le Worker](/docs/self-hosting/upgrade-backup-remove/).** Seule une copie de `worker.db` contient aussi les titres de vos espaces de travail.

## Limites propres à certains agents {#limits-of-single-agents}

- **Command Code** reçoit la mémoire, mais il ne peut enregistrer une entrée qu’avec **Bypass permissions**. Dans son autre mode, il refuse toute commande qui nécessite une autorisation.
- **Codex et Muse Code** doivent exécuter `leapmux` en dehors de leur sandbox lorsque le réseau de celle-ci est désactivé : ils demandent donc l’autorisation de le faire. LeapMux [autorise lui-même les commandes `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), sauf sur une machine Windows. Vous voyez toutes les autres demandes.
- **Les sous-agents d’un programme** ne reçoivent pas la mémoire automatiquement, sauf dans Codex, Antigravity CLI et DeepSeek Harness. Ils peuvent la lire avec `leapmux memory list`.

## Utiliser la ligne de commande {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

La page [Commandes de la mémoire et des rôles](/docs/reference/commands/memory/) répertorie toutes les commandes.

## En cas de problème {#if-something-goes-wrong}

### Deux dépôts doivent partager leurs entrées {#two-repositories-should-share-their-entries}

LeapMux identifie un dépôt par son dépôt distant (remote). Lorsque vous changez le dépôt distant d’un checkout, LeapMux vous demande si vous souhaitez conserver les entrées. Pour un fork ou un miroir, choisissez **Same Repository As…** dans le menu **`⋯`** du dépôt. Les agents des deux dépôts lisent alors les entrées des deux.

### Une entrée affiche « Not sent yet » {#an-entry-shows-not-sent-yet}

Cette machine ne parvient pas à joindre le Hub, ou elle attend encore qu’une autre machine lui envoie une copie de la mémoire. Aucune autre machine ni aucun agent n’a donc encore reçu l’entrée. LeapMux envoie l’entrée lorsque la connexion est rétablie ou que la copie est arrivée.

## Pages associées {#related}

- [Onglets qui ont besoin de vous](/docs/workspace/attention/) : examinez ce que les agents ont modifié et répondez à leurs questions.
- [Démarrer un agent](/docs/agents/start-an-agent/) : choisissez le programme, le modèle et le rôle.
- [Archiver ou supprimer un espace de travail](/docs/workspace/archive-and-delete/) : décidez de ce que deviennent les entrées d’un espace de travail.
