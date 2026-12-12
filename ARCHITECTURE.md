# Orion — architecture (2.0.3)

> **Statut du document — dernière vérification : 2026-12-08.**
> Version documentée **2.0.3** (fichier `VERSION`, tag `v2.0.3` et section
> `CHANGELOG.md` alignés ; vérifié par `scripts/check-version.sh`). Dernier commit
> 2026-10-19 (#469). 21 issues ouvertes, dont 2 incidents de production
> (#399, #398, ouverts depuis le 2026-08-17).
> Mergé le 2026-12-08 (docs-rework) ; vérifié par relecture le 2026-12-08.

Orion est un runtime Go local lancé par l'hôte applicatif. Il admet les
capsules ZabCanvas signées, prépare les programmes Blue validés et publie
leurs sorties au récepteur LSDP natif partagé. Solar rend le LSML avec
Retina, porteur PC/desktop de Vision (chapeau maître du rendu LSML,
décision 2026-12-11 ; Iris est son porteur mobile Android, dans
`lumencast-vision`, hors du chemin Orion → Solar). Aucun bundle Solar
n'est compilé au switch. Program, Preview,
générations et sessions de test ont leurs identités et ressources natives
distinctes.

## 1. Frontières

```text
ZabCanvas (capsules signées)
  → Orion : admission → Blue → publication LSDP natif
      ├─ Solar (rendu LSML, Retina / Vision PC) — solar/program, solar/preview
      └─ Pulsar (composition / encodage / RTMP) — via Prism / hôte
  → Prism : pilote Orion via ZabGate (scene-intent, operator/call|resolve)
```

Orion ne rend rien, ne diffuse rien, ne touche ni à l'encodage ni au RTMP.
Il orchestre. Les ressources de rendu sont `solar/program`,
`solar/preview`, `solar/generations`, `solar/sessions` ; `orion/state` porte
les projections de contrôle. Les anciennes routes push/store et LSDP/1 de
rendu ne sont pas enregistrées par l'exécutable.

## 2. Admission et identités

L'adresse source est `artifact_set_digest` ; Blue et l'interface opérateur
utilisent `scene_digest`. Dans le document `orion.scene-control.v1`,
`scene_version` identifie l'ensemble admis ; dans les documents complets
`solar/program` et `solar/preview`, `scene_version` conserve l'adresse LSML
publiée par Canvas et `x-orion-artifact-set` transporte séparément l'identité
admise. **Ces identités peuvent différer et ne doivent jamais être
substituées.**

Admission : référence signée, digests, bail de commit par voie, barrière
native. La clé admise reste distincte de l'adresse LSML `scene_version`.

## 3. Exécution Blue

`internal/bluehost` et `internal/bluewire` : step initial avant ticks,
calls/awaits typés, événements bornés. Program et Preview ont chacun leur
instance Blue. Les stream-rules ont leurs propres instances et survivent au
changement de scène. Après finalisation d'un switch, aucun rollback
distribué d'effets externes n'est promis. Seule la sélection désirée et les
sources/capsules immuables sont persistées ; les mutations live restent en RAM.

## 4. Publication et reprise native

`internal/lsdpreception` conserve l'identité de transaction pendant une
reprise transport, expose l'état de livraison et refuse un résultat ambigu
après perte de reçu. Queue bornée. La coordination utilise
`x-solar-transition` uniquement dans la ressource de scène en RAM
(request_id, phase prepare/commit/finalize/abort, source candidate). Solar
prépare un frame caché, conserve l'ancien pour compensation et écrit son
acquittement dans `/solar_presentation_program` ou `preview` de
`orion/state`. Les Blue sont bloquées pendant cette fenêtre.

## 5. Sélection déclarative des scènes

`docs/development/scene-control.md` : préparer d'abord une capsule signée
via `POST /api/v1/runtime/scene-catalog` (même corps, même autorité que
scene-intent : `take-on-air` pour Program, `prepare-preview` pour Preview).
La préparation vérifie les octets sans activer ni exécuter Blue. Puis
mutation native absolue sur `/scene_control/defaults/desired/program` ou
`preview`, avec les trois identités exactes du catalogue. Orion attribue un
identifiant d'activation frais quand la sélection change ; rejouer la même
sélection ou modifier `observed` n'exécute pas de nouvel on-start.
Orion publie `preparing`, `active`, `failed` ou `superseded`, avec
`activation_id`, `scene_id`, `scene_version` et une raison en cas d'échec.
`active` suit l'acquittement Solar et le commit de l'instance Blue.

Journalisation des décisions : l'émetteur Continuum (`internal/continuum`,
mergé sur `main` le 2026-12-11, `b642ba25`) envoie chaque décision
`SceneControl` en `intent` à `continuum_writer` (socket Unix) avant
exécution, `abort` si échec ou superseded. Frontière : Orion décide,
Continuum journalise et rejoue. **Inerte sans `ORION_CONTINUUM_SOCKET`**
(vide ou non définie = désactivé) ; activation production non faite,
named pipe Windows restant. Voir `docs/contracts/continuum-emitter.md`.

## 6. Le défaut #398 — ce que l'architecture doit interdire

`MirrorFor(sceneID string)` ne peut pas exprimer le flux : la signature
elle-même est incapable de distinguer antenne et preview. Le correctif
n'est pas un argument ajouté à un appel, c'est une signature qui rend
l'erreur **inexprimable** (flux en paramètre, type distinct par flux).
En défense en profondeur, Solar doit décider et documenter son comportement
face à une projection portant un `target` inattendu (filtrer ou refuser) —
aujourd'hui il accepte tout. Voir `WORK-ITEMS.md` ORI-P0-2 et
[`docs/architecture/switch-authority.md`](docs/architecture/switch-authority.md) (décision canonique).

## 7. Dépendances vendues — drift silencieux

`go.mod` épingle `Lumencast/lumencast-go v0.3.2` avec un `replace` vers
`./third_party/lumencast-go` : **le SDK est vendu dans le repo**. Tout
correctif amont exige une resynchronisation manuelle, sans test qui
l'attrape. Même pattern côté Prism (`resources/lumencast/compiler`).
Voir `WORK-ITEMS.md` ORI-P1-2 : une seule source de vérité par dépendance
vendue, avec version épinglée et procédure de resync documentée et testée.

## 8. Ce qui n'est pas prouvé

- L'impact spectateur du redémarrage toutes les ~6 min (#399) n'est pas
  mesuré (drain WebSocket ou coupure sèche, ~0,3 ms entre `shutdown signal`
  et `orion stopped`).
- Le mode de boot réel de la production (`dual`/`lsdp` vs `bespoke`) n'est
  pas établi — il détermine la gravité réelle de #398.
- La campagne de maturité du 2026-10-05 est locale (`PASS_LOCAL_READY_FOR_PRISM_INTEGRATION`) :
  ce n'est pas une preuve de production.
