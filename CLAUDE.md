# Orion — contexte (CLAUDE.md)

> Mergé le 2026-12-08 (docs-rework). Dernière vérification des faits :
> 2026-12-08. Version documentée : 2.0.3 (fichier `VERSION`, tag `v2.0.3` et
> `CHANGELOG.md` alignés ; vérifié par `scripts/check-version.sh`).

Orion est un runtime Go local lancé par l'hôte applicatif. Il admet les
capsules ZabCanvas signées, prépare les programmes Blue validés et publie
leurs sorties au récepteur LSDP natif partagé. Solar rend le LSML avec
Vision. Aucun bundle Solar n'est compilé au switch.

## Points d'entrée et invariants

- `cmd/orion/main.go` injecte les dépendances, secrets locaux, catalogue et
  producer.
- `internal/api/public.go` est le propriétaire des routes réellement
  enregistrées — **il fait foi**. Les ADR et runbooks anciens sont des
  traces historiques, pas la vérité des routes.
- `internal/api/scene_intent.go` admet la référence source/Blue et tient le
  bail de commit bluehost par voie jusqu'à la barrière native ; Preview
  reste indépendante.
- `internal/lsdpreception` conserve la transaction pendant une reprise
  transport, expose l'état de livraison et refuse un résultat ambigu après
  perte de reçu.
- `internal/streamcontrol` conserve les règles et intentions en LSML, puis
  réconcilie les processus possédés. Ce fichier est un snapshot durable, pas
  un abonnement.
- `internal/providers` et `internal/bluehost` possèdent les capacités typées,
  disponibilité et politiques Preview. Le catalogue Blue authorable est externe.

## Lecture et validation

Lire `README.md`, `docs/development/scene-feature-map.md` et le README du
propriétaire. Pour les contrats de source/admission :
`docs/development/source-render-boundary.md`. Pour une capacité :
`docs/development/extending-orion.md`. Pour les incidents natifs :
`docs/runbooks/native-recovery.md`. `.env.template` et `internal/config`
font autorité sur la configuration. Ne pas confondre un port ouvert avec la
readiness.

```sh
go test ./...
go vet ./...
staticcheck ./...
go build -o ./bin/orion ./cmd/orion
```

Les scénarios Rust, CEF, caméra et Marker demandent un opt-in et des preuves
séparées ; leur skip ne valide pas le chemin réel. La campagne locale du
5 octobre 2026 est référencée dans `docs/development/maturity.md`, avec
hashes et exclusions.

## Interdits (incidents ouverts)

- Ne pas déployer en production sans avoir lu #399 et #398 (voir README).
- Ne pas modifier la rotation d'identité workload mTLS sans clearance
  Bastion.
- Ne pas corriger #398 en ajoutant un argument à un appel : la signature
  `MirrorFor` doit rendre l'erreur inexprimable (flux en paramètre).
- Ne pas substituer `artifact_set_digest`, `scene_digest` et
  `scene_version` : ces identités peuvent différer.
