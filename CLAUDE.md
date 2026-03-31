# s3clone — CLAUDE.md

Serveur de stockage objet compatible S3 écrit en Go. Zéro dépendance externe (stdlib uniquement). Conçu pour tourner en Docker, avec une interface web intégrée et une compatibilité complète avec les SDKs AWS.

---

## Structure du projet

```
s3clone/
├── cmd/server/main.go              # Point d'entrée — init logger slog, charge config, démarre serveur
├── internal/
│   ├── config/config.go            # Config via variables d'environnement
│   ├── auth/
│   │   ├── sigv4.go                # Validation AWS Signature V4 (header-based)
│   │   └── presign.go              # Génération et validation presigned URLs
│   ├── storage/
│   │   └── local.go                # Backend filesystem local
│   ├── handlers/
│   │   └── handlers.go             # Handlers HTTP S3 (XML responses)
│   ├── server/
│   │   └── server.go               # HTTP server, routing, middleware (auth + CORS + logging)
│   └── ui/
│       ├── ui.go                   # API JSON pour l'interface web (/ui/api/*)
│       └── static/index.html       # SPA vanilla JS/CSS embeddée via go:embed
├── Dockerfile                      # Multi-stage build: golang:1.22-alpine → alpine:3.19
└── go.mod                          # module github.com/s3clone/s3clone, go 1.22
```

---

## Configuration (variables d'environnement)

| Variable        | Défaut         | Description                                    |
|-----------------|----------------|------------------------------------------------|
| `LISTEN`        | `:9000`        | Adresse d'écoute du serveur                    |
| `DATA_DIR`      | `/data`        | Répertoire racine des données                  |
| `ACCESS_KEY`    | `minioadmin`   | Clé d'accès AWS                                |
| `SECRET_KEY`    | `minioadmin`   | Clé secrète AWS                                |
| `REGION`        | `us-east-1`    | Région S3                                      |
| `AUTH_DISABLED` | `false`        | Désactive la validation SigV4 si `true`        |
| `DEBUG_AUTH`    | `false`        | Log le canonical request en cas d'échec SigV4 |

---

## Endpoints S3 implémentés

| Méthode  | Path                    | Description               |
|----------|-------------------------|---------------------------|
| `GET`    | `/`                     | ListBuckets               |
| `PUT`    | `/{bucket}`             | CreateBucket              |
| `DELETE` | `/{bucket}`             | DeleteBucket              |
| `HEAD`   | `/{bucket}`             | BucketExists              |
| `GET`    | `/{bucket}`             | ListObjectsV2             |
| `PUT`    | `/{bucket}/{key}`       | PutObject                 |
| `GET`    | `/{bucket}/{key}`       | GetObject                 |
| `HEAD`   | `/{bucket}/{key}`       | HeadObject                |
| `DELETE` | `/{bucket}/{key}`       | DeleteObject              |

Query params ListObjects supportés : `prefix`, `delimiter`, `max-keys`, `start-after`, `list-type`.

Réponses XML conformes au protocole S3 (namespace `http://s3.amazonaws.com/doc/2006-03-01/`). Les erreurs respectent le format `<Error><Code>...</Code><Message>...</Message></Error>`.

---

## Endpoints UI (pas de auth S3)

| Méthode  | Path                          | Description                             |
|----------|-------------------------------|-----------------------------------------|
| `GET`    | `/ui/`                        | Interface web (SPA HTML)                |
| `GET`    | `/ui/api/buckets`             | Liste buckets (JSON)                    |
| `POST`   | `/ui/api/buckets`             | Créer bucket `{"name":"..."}`           |
| `DELETE` | `/ui/api/buckets?name=x`      | Supprimer bucket                        |
| `GET`    | `/ui/api/objects?bucket=x`    | Lister objets (JSON)                    |
| `DELETE` | `/ui/api/objects?bucket=x&key=y` | Supprimer objet                      |
| `GET`    | `/ui/api/presign?bucket=x&key=y&method=GET&expires=3600` | Générer presigned URL |

---

## Stockage filesystem

Structure des données dans `DATA_DIR` :

```
/data/
├── {bucket}/
│   ├── {key}           # Contenu brut de l'objet
│   ├── {key}.meta      # JSON : key, size, etag, last_modified, content_type, user_meta
│   └── {prefix}/{key}  # Objets avec slash dans la clé (répertoires réels)
```

- L'ETag est le MD5 du contenu au format `"<hex>"` (guillemets inclus, conforme S3)
- Les métadonnées user (`x-amz-meta-*`) sont stockées dans `.meta`
- `ListObjects` utilise `filepath.WalkDir` — pas d'index, O(n) sur le nombre d'objets

---

## Auth — AWS Signature V4

### Header-based (`internal/auth/sigv4.go`)

Validation standard SigV4 :
1. Parse le header `Authorization: AWS4-HMAC-SHA256 Credential=..., SignedHeaders=..., Signature=...`
2. Reconstruit le canonical request (méthode, URI, query string, headers, body hash)
3. Calcule le string to sign et la signing key dérivée
4. Compare avec HMAC-SHA256 constant-time

**Points critiques** :
- `content-length` est lu depuis `r.ContentLength` (pas `r.Header`) — Go stocke cette valeur séparément
- Les valeurs de header sont "collapsées" (multiple whitespace → un espace) selon la spec SigV4
- Le canonical URI re-encode le path : seuls les caractères unreserved RFC 3986 (`A-Z a-z 0-9 - _ . ~`) restent tels quels, tout le reste est `%XX` (uppercase)
- Les slashes `/` sont préservés comme séparateurs de path
- Le canonical query string utilise `awsEscape()` — NE PAS utiliser l'ancienne `escape()` qui faisait `strings.ToUpper()` sur toute la string

### Presigned URLs (`internal/auth/presign.go`)

- Paramètres dans la query string : `X-Amz-Algorithm`, `X-Amz-Credential`, `X-Amz-Date`, `X-Amz-Expires`, `X-Amz-SignedHeaders`, `X-Amz-Signature`
- Body hash fixé à `UNSIGNED-PAYLOAD`
- La validation retire `X-Amz-Signature` de la query string avant de reconstruire le canonical request
- `GeneratePresignedURL` prend un `host` en paramètre — ce host doit être celui que le client final utilisera (pas l'hostname Docker interne si accès depuis browser)

---

## Middleware (server.go)

Ordre d'exécution pour les routes S3 :

1. Redirect browser root (`GET /` + `Accept: text/html`) → `/ui/`
2. Headers CORS (`Access-Control-Allow-*`) sur toutes les réponses
3. Preflight `OPTIONS` → 204 immédiat
4. Headers `Server: s3clone` et `x-amz-request-id: s3clone`
5. Validation auth (si `AUTH_DISABLED != true`) :
   - Détecte presigned via `IsPresigned(r)` (présence de `X-Amz-Algorithm` query param)
   - Appelle `ValidatePresigned` ou `Validate` selon le cas
6. Wrap du `ResponseWriter` pour capturer status et bytes écrits
7. Handler S3
8. Log structuré `slog.Info("request", ...)` avec method, path, status, duration_ms, bytes, remote

---

## Tests unitaires

```bash
go test ./...                    # Tous les tests
go test ./internal/storage/...   # Storage uniquement
go test ./internal/auth/...      # Auth uniquement
go test ./internal/handlers/...  # Handlers uniquement
go test -v ./...                 # Verbose
```

| Package     | Fichier            | Couverture                                              |
|-------------|--------------------|---------------------------------------------------------|
| `storage`   | `local_test.go`    | CRUD buckets/objets, prefix, delimiter, maxKeys, startAfter |
| `auth`      | `auth_test.go`     | Presign round-trip GET/PUT, expiry, mauvaises credentials, SigV4 header |
| `handlers`  | `handlers_test.go` | Tous les endpoints S3 via `httptest` sans auth          |

Les tests handlers créent un `storage.Local` sur `t.TempDir()` et appellent le handler directement — aucun serveur HTTP réel, pas d'auth.

---

## Docker

```bash
# Build seul
docker build -t s3clone .

# Depuis la racine du repo parent (avec s3-demo)
cd ..
docker compose up --build
```

Le `docker-compose.yml` est à la racine `S3/` (pas dans ce répertoire) — il orchestre s3clone ET s3-demo ensemble.

Image finale : ~15 MB (alpine:3.19 + binaire Go statique).

---

## Bugs connus et décisions d'architecture

### Décisions prises

- **Pas de multipart upload** — fichiers > 5 GB non supportés. À implémenter : `POST /{bucket}/{key}?uploads`, `PUT /{bucket}/{key}?partNumber=N&uploadId=X`, `POST /{bucket}/{key}?uploadId=X`.
- **Pas de chiffrement** — les objets sont stockés en clair sur le filesystem.
- **Pas de réplication** — single node uniquement. La roadmap prévoit consistent hashing multi-nœuds.
- **Pas d'etcd** — les métadonnées sont dans des fichiers `.meta` JSON côte à côte avec les objets.
- **ListObjects O(n)** — `filepath.WalkDir` sur tout le bucket à chaque requête. Acceptable pour MVP, problématique au-delà de ~100k objets.
- **UI sans auth** — les routes `/ui/*` bypassent la validation SigV4 intentionnellement. À sécuriser si exposé publiquement.

### Pièges SigV4

- **`content-length` manquant** : Go ne met PAS `Content-Length` dans `r.Header`, uniquement dans `r.ContentLength`. Le AWS SDK v3 inclut `content-length` dans les `SignedHeaders` pour les PUT. Traitement spécial obligatoire dans `buildCanonicalHeaders`.
- **`escape()` bug historique** : l'ancienne version faisait `strings.ToUpper()` sur toute la string, uppercasant les noms de paramètres (`prefix` → `PREFIX`). Corrigé dans `awsEscape()`.
- **Presigned URL host** : si un proxy/load balancer change le hostname, les presigned URLs générées par `GeneratePresignedURL` seront invalides. Le host passé à cette fonction doit correspondre au host que le client final utilisera.
- **Checksum SDK v3** : AWS SDK v3 ajoute `x-amz-checksum-mode=ENABLED` et `x-id=GetObject` aux presigned URLs de GetObject. Notre validateur les inclut automatiquement dans le canonical query string.

---

## Prochaines étapes (roadmap)

1. **Multipart upload** — requis pour fichiers > 5 GB
2. **DeleteObjects** (batch) — `POST /{bucket}?delete`
3. **Chiffrement AES-256-GCM** — par chunk, clé par client
4. **Distribution multi-nœuds** — consistent hashing, facteur de réplication 3
5. **Metadata store etcd** — remplacer les `.meta` fichiers
6. **IAM / permissions par client** — politiques par bucket
