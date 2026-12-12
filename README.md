# Orion

> **Statut — dernière vérification : 2026-12-08.**
> **Version : 2.0.3** (fichier `VERSION`, tag `v2.0.3` et section
> `CHANGELOG.md` alignés ; vérifié par `scripts/check-version.sh` et
> `version_test.go`).
> **État : actif, mais fragile en production.** Dernier commit 2026-10-19
> (merge #469). **21 issues ouvertes**, dont **2 incidents de production
> ouverts depuis le 2026-08-17** — lire « Incidents ouverts » avant tout
> usage en production.
>
> Ce fichier est la réécriture mergée le 2026-12-08 (docs-rework). Elle prolonge
> le README corrigé le matin même :
> décision d'autorité de switch, tableau des incidents, drift de version.

## Ce que c'est

Orion est le **runtime local d'exécution des shows** de la plateforme
ZabLaboratory. Il admet les capsules signées ZabCanvas, exécute leurs
programmes Blue validés, expose les contrats opérateur et publie les
mutations LSML au récepteur LSDP natif partagé. Solar rend ces documents
avec Retina, porteur PC/desktop de Vision.

> **Nommage (décision 2026-12-11) :** **Vision** est le chapeau maître du
> rendu LSML. Le porteur PC/desktop du chemin décrit ici — présenté
> jusqu'ici simplement comme « Vision », hébergé par Solar — s'appelle
> **Retina**. **Iris** est le porteur mobile Android de Vision (dans
> [Lumencast/lumencast-vision](https://github.com/Lumencast/lumencast-vision),
> base pour construire d'autres apps) ; il n'est pas dans le chemin
> Orion → Solar décrit ici. Les identifiants techniques existants
> (`presentation=vision`, noms de scripts et de fichiers) sont inchangés.

Un changement de scène ne compile aucun bundle Solar.

Program et Preview ont chacun leur instance Blue et leur ressource native.
Les stream-rules ont leurs propres instances et survivent au changement de
scène. Le LSML durable stream-control conserve les règles activées et
l'intention des applications.

Orion est **stateless** (depuis #15 / #331) : pas de base de données, pas
d'état durable propre — l'état durable vit dans le LSML stream-control et
dans les projections.

## Ce que ce n'est pas

- **Pas un moteur de rendu.** Orion ne rend rien à l'écran : Solar rend
  avec Retina (Vision PC), Pulsar compose et diffuse. Orion orchestre.
- **Pas un service de diffusion.** Il ne touche ni à l'encodage ni au RTMP.
- **Pas l'ancien Orion « stream + WHIP / MediaMTX ».** Le modèle d'avant
  juin 2026 (`/orion/api/v1/streams`, `start`/`stop`, `mediamtx_path`,
  `whip_endpoint`) n'existe plus. Les clients qui parlent encore ce modèle
  (par exemple mPrism) ne peuvent plus parler à l'Orion actuel.
- **Pas un service déployable tel quel en production aujourd'hui** : voir
  les incidents ouverts ci-dessous.

## Place dans l'écosystème

```text
ZabCanvas (authoring, capsules signées)
  → Orion (Go, loopback 4007) : exécute Blue, publie LSML via LSDP natif
      ├─ Solar (rendu de scènes versionnées) → Retina rend (Vision PC, Rust GPU)
      └─ Pulsar (OBS headless, Windows) : composition / encodage / RTMP
  → Prism (station Electron) : pilote Orion via ZabGate
```

Dépôts liés : Prism, Solar, Blue, Pulsar, ZabCanvas,
[Lumencast](https://github.com/Lumencast/lumencast-protocol).

**Autorité de switch (décision) : Orion est le décideur en live.**
L'opérateur (via Prism) envoie `scene-intent` à Orion (`take-on-air` /
`prepare-preview`) ; Orion admet, exécute Blue, publie le desired
Program/Preview ; Solar prépare ; **Pulsar exécute** le Take à la frontière
de frame et en est le seul auteur. Voir `docs/architecture/switch-authority.md`.

## Incidents ouverts — à lire avant tout usage en production

Vérifiés ouverts le 2026-12-08 (21 issues ouvertes au total) :

| Issue | Titre | Depuis | Gravité |
|---|---|---|---|
| #399 | Orion redémarre entièrement toutes les ~6 min en prod — rotation workload mTLS appelle `docker restart` | 2026-08-17 | **P0** — risque n° 1 du dépôt |
| #398 | `prepare-preview` projette sur le fil de l'antenne — `MirrorFor` câblé en dur, slot ignoré | 2026-08-17 | **P0** — un prepare-preview peut atteindre l'antenne |

Autres issues ouvertes notables : #396 (gate `boundLeafSet` inactif),
#340 / #339 (retrait DB/runtime/credentials legacy et cutover borné),
#318 (clearance Bastion, régime d'accès du dépôt de build, ADR 018),
#292 / #286 / #285 / #283 (overlay-apps et routes opérateur), #274
(collapse au lieu de drop silencieux quand le buffer WS est plein), #24
(wire LSDP/1.1 via lumencast-go, ADR 007), #457 (perf ingress : double
décodage des enveloppes d'événements Blue).

### #399 — en une phrase

Le timer systemd de rotation d'identité workload vérifie toutes les 2 min
et rote dès qu'il reste moins de 240 s de validité à un certificat mTLS dont
la durée de vie totale est d'environ 10 min : la condition est vraie toutes
les ~6 min, et chaque rotation appelle `docker restart orion` en dur.
L'impact spectateur n'est pas mesuré. Le correctif exige une clearance
Bastion (identité workload, mTLS).

### #398 — en une phrase

`cmd/orion/main.go` câble le pont de projection de `scene-intent` en dur sur
le fil de l'antenne, et `startBridge` ignore le slot : un `prepare-preview`
projette ses deltas sur l'antenne, et Solar ne filtre pas sur le champ
`target`. La gravité réelle dépend du mode de boot en production
(`dual`/`lsdp` vs `bespoke`) — fait à établir avant de conclure.

## Version

| Élément | Valeur vérifiée 2026-12-08 |
|---|---|
| Orion | **2.0.3** (`VERSION`, tag `v2.0.3`, `CHANGELOG.md`) |
| Go | 1.26.2 |
| Blue runtime | v4.4.0 (manifest épinglé, #468) |
| lumencast-go | v0.3.2, avec `replace` vers `./third_party/lumencast-go` (**fork vendu dans le repo**) |
| Blue runtime Go | v0.1.1 |

## Stack

Go 1.26.2, ~23 packages `internal/` ; `go.mod` : `Lumencast/lumencast-go
v0.3.2` (vendu), `Blue/runtime/go v0.1.1`, pgx, prometheus. Loopback 4007,
diagnostic 4017. Campagne locale du 2026-10-05 : 1812 tests Go
(`docs/development/maturity.md`, verdict `PASS_LOCAL_READY_FOR_PRISM_INTEGRATION`).

## Contrats

- `orion.scene-control.v1` — document LSML de sélection déclarative
  (desired/observed Program/Preview, `scene_version` = `artifact_set_digest`
  dans ce document, à ne pas confondre avec l'adresse LSML publiée par
  Canvas). Voir `docs/contracts/README.md` et
  `docs/development/scene-control.md`.
- `orion.lane-commit.v1` — commit de voie côté Orion.
- Émetteur Continuum — **mergé sur `main` le 2026-12-11**
  (`b642ba25e20c22cdf5b41c26ab6daace130c5b89`). Frontière : **Orion
  décide, Continuum journalise et rejoue.** L'`intent` est journalisé
  avant l'exécution (socket Unix vers `continuum_writer`), `abort` si
  la décision échoue ou est superseded, replay qui re-décide et
  reproduit la scène finale ; ack writer p50 0,072 ms (preuve VM
  2026-12-11). Surface couverte : `SceneControl` seulement.
  **Inerte sans `ORION_CONTINUUM_SOCKET`** (vide ou non définie =
  émetteur désactivé, comportement inchangé) ; activation production
  non faite, named pipe Windows restant. Voir
  `docs/contracts/continuum-emitter.md`.
- Admission : référence signée, digests distincts (`artifact_set_digest`,
  `scene_digest`, `scene_version` — ces valeurs peuvent différer), bail de
  commit par voie, barrière native.
- Surface opérateur : `POST /api/v1/host/scene-intent`,
  `GET /api/v1/host/status`, `GET /api/v1/cockpit/contracts`,
  `POST /api/v1/operator/call|resolve`, `GET /api/v1/runtime/host-surface`,
  `GET /api/v1/show/stream-rules`, `GET /api/v1/show/overlay-apps`,
  `GET /api/v1/ready`. **`internal/api/public.go` fait foi** : les ADR et
  runbooks anciens sont des traces historiques, pas la vérité des routes.

## Responsabilités

| Responsabilité | Propriétaire | Contrat |
|---|---|---|
| Démarrage et autorité locale | `cmd/orion/main.go` | Loopback et secret de handshake par requête |
| Admission de scène | `internal/api/scene_intent.go` | Référence signée, digests, bail de commit par voie, barrière native |
| Exécution Blue | `internal/bluehost`, `internal/bluewire` | Step initial avant ticks ; calls/awaits typés, événements bornés |
| Publication et reprise native | `internal/lsdpreception` | Identité de transaction conservée, queue bornée, refus des résultats ambigus |
| Règles et processus locaux | `internal/streamcontrol` | Intention atomique durable, PID possédé, réconciliation et OFF |
| Journalisation des décisions | `internal/continuum` | `intent`/`abort` vers `continuum_writer` ; inerte sans `ORION_CONTINUUM_SOCKET` |
| Affichage et médias | Solar, Retina (Vision PC), Pulsar | Révision source exacte, textures caméra, composition CEF |

## Limites honnêtes

- Migration qualifiée localement, sans publication ni déploiement.
- Un petit LSML déclarant une scène désirée ne déclenche pas encore
  l'admission coordonnée Blue/contrats/Solar.
- La synchronisation et le transfert d'autorité Prism restent hors de ce
  périmètre.
- Les ADR/runbooks anciens sont des traces historiques, pas la vérité des
  routes — `internal/api/public.go` fait foi.
- Dernier commit 2026-10-19 : ~7 semaines de silence au 2026-12-08.

## Docs

- [docs/architecture/overview.md](docs/architecture/overview.md) — frontières, admission, Blue, LSDP natif.
- [docs/contracts/README.md](docs/contracts/README.md) — contrats versionnés.
- [docs/contracts/continuum-emitter.md](docs/contracts/continuum-emitter.md) — émetteur Continuum (mergé, inerte sans `ORION_CONTINUUM_SOCKET`).
- [docs/runbooks/](docs/runbooks/) — runbooks, dont les deux incidents.
- [docs/adr/ADR-INDEX.md](docs/adr/ADR-INDEX.md) — index ADR (16 ADR).
- [docs/WORK-ITEMS.md](docs/WORK-ITEMS.md) — problèmes, gravités, actions vers 20/20.
- [docs/RESTE-A-FAIRE.md](docs/RESTE-A-FAIRE.md) — reste à faire : décisions à prendre (CI, bascule capsule 2027-01-08), travail restant, faits (#399, #398, runners).
- Repo : `docs/development/maturity.md`, `docs/development/source-render-boundary.md`,
  `docs/development/scene-control.md`, `docs/runbooks/native-recovery.md`.
