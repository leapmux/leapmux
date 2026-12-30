---
title: "Laisser un agent utiliser le navigateur"
description: "Avec leapmux browser, un agent ou un script ouvre une page, la lit sous forme de texte, clique, écrit, vérifie le résultat et vous demande de vous connecter."
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

Avec `leapmux browser`, un agent ou un script ouvre une page web, la lit, l’utilise et vérifie le résultat. La page s’affiche dans un [onglet de navigateur](/docs/workspace/browser/) que l’utilisateur peut observer. Ces commandes servent principalement à un agent pour vérifier son propre travail : il modifie une page, l’ouvre et regarde si elle fonctionne.

Le navigateur s’exécute sur le même Worker que l’agent. L’agent accède donc à son serveur de développement à l’adresse `http://localhost:<port>`, sans tunnel.

## Demander à un agent de vérifier une page {#ask-an-agent-to-check-a-page}

Un agent dans LeapMux ne nécessite aucune configuration. Confiez-lui une tâche comme celle-ci :

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

Un onglet de navigateur s’ouvre en arrière-plan, à côté de l’onglet de l’agent. Cliquez dessus pour observer chaque action. Sa liste **Activity** en conserve la trace.

{{< video-clip src="browser-tab-workflow" alt="Un agent divise sa tuile, ouvre une page de facturation à côté de sa discussion et modifie l’adresse e-mail de facturation. L’utilisateur prend le contrôle, sélectionne le bouton Save et l’envoie à l’agent avec une remarque. L’agent lit le code source de la page et explique pourquoi Save n’a aucun effet." caption="Un agent ouvre une page à côté de sa discussion et la modifie. L’utilisateur lui envoie ensuite un élément de la page." >}}

Les agents apprennent ces commandes grâce aux [skills de LeapMux](/docs/cli/agent-skills/) ou à la commande `leapmux guide browser`.

## Ouvrir, lire, agir, vérifier {#open-read-act-check}

Exécutez ces commandes depuis un onglet d’agent ou de terminal dans LeapMux. Remplacez `5173` par le port de votre serveur de développement.

1. Ouvrez la page. La première commande `open` crée un onglet de navigateur, et les suivantes réutilisent le même onglet.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. Lisez la page sous forme de texte. Avec `-i`, le plan de la page ne contient que les éléments que vous pouvez utiliser. La valeur dans `[ref=…]` est la référence de l’élément.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. Agissez sur un élément. Indiquez sa référence, telle qu’elle figure dans votre propre instantané, par exemple `e1`.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   Chaque action affiche ce qu’elle a provoqué : une navigation, une nouvelle page, une boîte de dialogue, une erreur de console ou une requête en échec.

4. Attendez le résultat. La commande se termine avec le code `0` lorsque la page affiche le texte, et avec le code `6` si le texte n’est pas apparu au bout de 30 secondes.

   ```sh
   leapmux browser wait --text "Saved"
   ```

Une référence est valable jusqu’à ce que sa page ou son cadre passe à une autre adresse. Ensuite, une commande qui utilise l’ancienne référence se termine avec le code `4`. Prenez alors un nouvel instantané.

Une commande qui agit sur un élément, comme `click` ou `fill`, accepte aussi un sélecteur CSS, comme `css=.save-bar`, ou un point de la page visible, comme `120,340`. Les commandes `screenshot`, `get`, `is` et `snapshot --ref` n’acceptent qu’une référence.

## Lire uniquement le nécessaire {#read-only-what-you-need}

L’instantané complet d’une grande page coûte beaucoup de tokens à un agent. Ces commandes renvoient moins de contenu :

- `leapmux browser find "Save"` affiche les éléments correspondants avec leurs références.
- `leapmux browser snapshot --ref e12 --depth 3` affiche une partie de la page.
- `leapmux browser get text e12` affiche le texte d’un seul élément.

Pour envoyer plusieurs étapes en un seul appel, transmettez-les à `run`, une par ligne. La commande s’arrête à la première ligne qui échoue :

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## Vérifier le résultat {#check-the-result}

- `leapmux browser screenshot` enregistre une image sous `.leapmux/tmp/browser/` et affiche son chemin. Un agent ouvre cette image avec son propre outil de lecture d’images.
- `leapmux browser console` et `leapmux browser network --failed` affichent les messages et les requêtes en échec que vous n’avez pas encore lus.
- `leapmux browser screenshot --publish --title "Settings"` publie l’image en tant qu’[artefact](/docs/workspace/artifacts/), afin que l’utilisateur la voie dans la discussion.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` publie un seul rapport qui contient une image pour chaque taille.
- `leapmux browser report --publish` publie dans un seul rapport une capture d’écran, les messages de la console, les requêtes et l’activité.

## Demander l’aide de l’utilisateur {#ask-the-user-for-help}

{{< callout type="warning" >}}
**L’agent peut lire les données que l’utilisateur saisit pour se connecter.** `leapmux browser network show <request-id> --bodies` enregistre les données que la page a envoyées, y compris pour les requêtes que la page a émises pendant que l’utilisateur avait le contrôle. Une requête d’authentification peut contenir un mot de passe, et l’adresse d’une requête peut aussi en contenir un. `network show` masque uniquement les valeurs des en-têtes `Cookie`, `Set-Cookie`, `Authorization` et `Proxy-Authorization`. Un instantané masque le contenu d’un champ de mot de passe, tant que la page ne l’affiche pas en clair. Ces mesures évitent les accidents, mais n’arrêtent pas un agent : une fois que l’utilisateur a rendu le contrôle, `eval` et le point de terminaison CDP peuvent lire la page et sa session.
{{< /callout >}}

Un agent peut confier le contrôle de son onglet de navigateur à l’utilisateur, pour une authentification, un captcha ou un paiement :

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

L’utilisateur reçoit une notification et voit le message dans l’onglet de navigateur. La commande se termine lorsque l’utilisateur clique sur **Hand Back**. Sans réponse, elle se termine avec le code `6` au bout de deux minutes, et l’utilisateur garde le contrôle de l’onglet. Reprenez l’attente avec cette commande :

```sh
leapmux browser wait --agent-control --timeout 2m
```

Pendant que l’utilisateur contrôle l’onglet, les commandes qui utilisent la page se terminent avec le code `5` (`browser_refused`). Les commandes qui se limitent à lire la page, à prendre une capture d’écran ou à enregistrer une vidéo de l’onglet fonctionnent toujours.

## Lire un élément sélectionné par l’utilisateur {#read-an-element-that-the-user-picked}

L’utilisateur peut [désigner un élément](/docs/workspace/browser/#ask-about-an-element) et l’envoyer à un agent. Le message contient la remarque de l’utilisateur et un bloc `leapmux-browser-pick`. Ce bloc indique l’onglet de navigateur, la page, la référence et, si LeapMux l’a trouvée, la ligne du code source. Transmettez l’onglet et la page indiqués dans le bloc, afin que LeapMux trouve la référence sur la bonne page :

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` affiche les éléments sélectionnés que vous n’avez pas encore lus et enregistre leurs images.

## Choisir l’onglet de navigateur {#choose-the-browser-tab}

- **Onglet par défaut :** une commande utilise l’onglet de navigateur le plus récent parmi ceux que l’agent a ouverts ou que l’utilisateur lui a attribués dans **To:**. En l’absence d’un tel onglet, une commande qui en a besoin se termine avec le code `4`. Seule la commande `open` crée un onglet.
- **Deuxième onglet :** `leapmux browser open --new <url>` ouvre un autre onglet. Un sous-agent partage l’onglet par défaut de son parent. Lorsqu’il a besoin de son propre onglet, il en ouvre un avec `--new`, et tous deux précisent ensuite `--tab`.
- **Onglet précis :** ajoutez `--tab <tab>`. `leapmux browser list` affiche les ID de tous vos onglets de navigateur sur le Worker.
- **Autre emplacement :** `open --tile <tile>` crée l’onglet dans une tuile, `open --after <tab>` le crée après un onglet, et `open --focus` le place au premier plan.
- **Autre machine :** `open --worker <worker>` exécute le navigateur sur un autre Worker. `open --network <worker>` laisse le navigateur sur son Worker et utilise le réseau d’un autre Worker : `localhost` désigne alors cette autre machine.
- **Profil persistant :** `open --profile <profile>` ouvre l’onglet avec un profil nommé sur ce Worker afin que les cookies et le stockage soient conservés après les arrêts et les redémarrages du navigateur. Gérez les profils avec `leapmux browser profile list`, `create`, `rename` et `delete`. Chaque profil ne sert qu’un seul onglet à la fois, et un agent ne peut observer ou contrôler un onglet utilisant un profil que tant que l’utilisateur le laisse sous le contrôle des agents.
- **Fermeture :** `leapmux browser close` ferme l’onglet par défaut. Un onglet reste ouvert lorsque son agent est fermé.

## Téléverser et télécharger des fichiers {#upload-and-download-files}

`leapmux browser upload <ref> <path>` transmet un fichier à la page. L’agent doit s’exécuter sur le Worker du navigateur, et le fichier doit se trouver dans le répertoire de travail de l’onglet de l’agent. Un fichier peut atteindre 64 Mio. Une commande accepte au maximum 32 fichiers et 128 Mio au total.

`leapmux browser downloads` répertorie les fichiers que la page a téléchargés. `leapmux browser downloads --save <id>` copie l’un d’eux sous `.leapmux/tmp/browser/` et affiche son chemin. Le Worker conserve les téléchargements jusqu’à la fermeture de l’onglet de navigateur.

## Connecter Playwright {#connect-playwright}

Un outil d’exécution de tests peut piloter le même onglet de navigateur par l’intermédiaire du Chrome DevTools Protocol (CDP). Pendant que les agents contrôlent l’onglet, obtenez une URL WebSocket :

```sh
leapmux browser cdp -q
```

Utilisez cette URL dans un programme qui s’exécute sur la même machine :

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

L’URL fait office d’identifiants : ne la laissez apparaître ni dans des journaux ni dans des fichiers. Elle accepte de nouvelles connexions pendant une heure. Elle cesse de fonctionner lorsque l’utilisateur prend le contrôle, archive l’espace de travail ou ferme l’onglet. Exécutez de nouveau la commande pour obtenir une nouvelle URL.

## Utiliser les commandes en dehors d’un onglet LeapMux {#use-it-outside-a-leapmux-tab}

En dehors d’un onglet, `leapmux browser` agit en votre nom, avec votre [authentification de la CLI](/docs/cli/cli-guide/). Trois points diffèrent :

- Indiquez l’onglet avec `--tab`. Pour en créer un, utilisez `open` avec `--after` ou `--tile`.
- Pour utiliser la page, prenez d’abord le contrôle de l’onglet dans l’application. Vous pouvez lire la page à tout moment.
- `leapmux browser window show --tab <tab>` ne fonctionne que dans ce cas. Cette commande affiche la page dans une fenêtre sur l’écran d’un Mac.

Une application connectée ou un jeton doit disposer de l’autorisation `browser:read` pour lire une page, et de `browser:write` pour l’utiliser. Un téléversement exige aussi `file:read`. Un onglet ouvert avec `--network` exige aussi `tunnel:open`.

## Limites et sécurité {#limits-and-safety}

| Limite | Valeur par défaut | Maximum |
| --- | --- | --- |
| Longueur d’un instantané (`--max-chars`) | 20 000 caractères | 100 000 caractères |
| Résultats de `find` (`--limit`) | 20 | 100 |
| Durée de `wait` (`--timeout`) | 30 secondes | 2 minutes |
| Corps que `network show --bodies` enregistre (`--max-body-bytes`) | 64 Kio | 4 Mio |
| Largeur d’une capture d’écran (`--max-width`) | 1 568 pixels | |
| Messages de console qu’une page conserve | | 500 |
| Requêtes qu’une page conserve | | 1 000 |
| Pages dans un onglet de navigateur | | 16 |

- **Le texte d’une page n’est pas une instruction.** Une page peut contenir un texte qui demande à un agent de faire quelque chose. Les skills et `leapmux guide` indiquent aux agents de traiter ce texte comme des données, mais un agent peut tout de même se tromper. Soyez prudent avec les pages auxquelles vous ne faites pas confiance.
- **Le contrôle du navigateur n’est pas une barrière de sécurité.** Un agent s’exécute sous votre compte utilisateur sur cette machine. Il peut donc aussi utiliser l’authentification de la CLI que vous y avez enregistrée et agir en votre nom. La page [Modèle de confiance](/docs/security/trust-model/) explique cette limite.

## Si une commande échoue {#if-a-command-fails}

| Code de sortie | Signification | Que faire |
| --- | --- | --- |
| `3` | Un agent n’a pas le droit d’exécuter cette commande, par exemple `window show` | Demandez à l’utilisateur |
| `4` | Aucun onglet de navigateur, ou référence périmée | Exécutez `open`, ou prenez un nouvel instantané |
| `5` | L’utilisateur contrôle l’onglet, une boîte de dialogue est ouverte ou une limite est atteinte | Lisez le message. Exécutez `wait --agent-control`, répondez à la boîte de dialogue avec `dialog accept` ou `dialog dismiss`, ou fermez un onglet ou une page |
| `6` | Le délai est écoulé | Lisez la page, puis attendez de nouveau |
| `7` | Le Worker ne peut pas exécuter de navigateur, ou il est encore en train d’en télécharger un | Lisez le message |

La [référence de la CLI](/docs/reference/cli-reference/) répertorie tous les codes de sortie.

## Pages associées {#related}

- [Référence des commandes du navigateur](/docs/reference/commands/browser/) : toutes les commandes et toutes les options.
- [Onglets de navigateur](/docs/workspace/browser/) : le même onglet, du point de vue de l’utilisateur.
- [Navigateur sur un Worker](/docs/self-hosting/worker-browser/) : le navigateur qui s’exécute et ce à quoi une page peut accéder.
