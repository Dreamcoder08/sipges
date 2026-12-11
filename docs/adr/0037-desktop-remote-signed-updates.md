# 0037 — Remote signed desktop updates over HTTPS with offline Ed25519 trust

## Status

Accepted (2026-12-10). Extends [0036](0036-desktop-go-with-bundled-postgresql.md) §5: the Go desktop
launcher (`sipges-desktop`) gains an optional HTTPS release feed while keeping the existing offline
Ed25519 signature verification, atomic swap, and local-folder fallback.

## Context

The owner, 2026-12-10: «muy bien algo que se me ha ocurrido es que todo este sincronizado por ejemplo
como hace herdr-app para auto-actualizarse o seleccionar un botton y actualizar todo la app , se
reinicia y mas casi de forma automatica asi debe ser el proyecto sipges , cuestiona con informacion
actualizada e la web 2026 diciembre», followed by «yes te autorizo todo and continue».

SIPGES already ships a transactional, recoverable desktop updater in Go
(`apps/api-go/internal/platform/desktoprelease`, `apps/api-go/internal/platform/desktopupdate`,
`apps/api-go/cmd/sipges-desktop`) and an admin-only UI notice (`DesktopUpdateNotice`,
`GET/POST /system/desktop/update`). Today `FindUpdate` only scans a local directory (`updates/`), so
delivering a new version to a Windows laptop still requires copying a release directory manually.

Facts verified on 2026-12-10:

- The repository `Dreamcoder08/sipges` is private; GitHub Releases assets on a private repository
  require a personal access token or GitHub App credential, which must never live on an end-user
  laptop.
- Current desktop update standards (The Update Framework / TUF, Velopack, Tauri `tauri-plugin-updater`,
  Herdr) converge on: (a) per-user installs under `%LOCALAPPDATA%` without UAC, (b) Ed25519 signatures
  verified against a pinned public key inside the installed binary rather than trusting HTTPS alone,
  (c) anti-downgrade and anti-freeze checks (`expires_at`) on signed manifests, (d) out-of-place
  staging and atomic pointer swap with automatic rollback, and (e) `ETag`/`If-None-Match` polling to
  avoid redundant traffic.
- Unlike terminal multiplexers such as Herdr (which pass Unix PTY descriptors across exec), SIPGES
  owns a local PostgreSQL 18 cluster with SQL migrations. Silent hot-swapping while a user edits data
  risks interrupting transactions; background download + explicit admin one-click apply and restart
  is safer and already matches `DesktopUpdateNotice`.
- Bundling PostgreSQL 18 inside every release zip makes routine app updates hundreds of megabytes,
  whereas the Go binaries (`api.exe`, `sipges-desktop.exe`) and embedded web assets are ~15–25 MB.

## Decision

1. **Reuse the existing Go updater core.** Remote delivery only adds an HTTPS feed downloader
   (`apps/api-go/internal/platform/desktopfeed`) that stages a verified local release directory and
   hands it to `desktopupdate` and `DesktopUpdateNotice`. Local directory updates continue to work
   offline when no feed URL is configured.
2. **One-click admin apply, never silent mid-session migration.** The launcher checks the feed in the
   background with conditional requests (`ETag` / `If-None-Match`), downloads and verifies the staged
   package out of place, and surfaces the update in `DesktopUpdateNotice`. Only an authenticated
   `admin` click applies the update, takes the pre-update copy, runs migrations, and restarts on the
   same port.
3. **Offline Ed25519 trust plus anti-freeze (`expiresAt`).** Every feed manifest (`feed.json` /
   `release.json`) is signed offline with the operator's Ed25519 private key (never stored in CI) and
   verified against the installed version's pinned `update-public-key.pem` before parsing or
   extracting any archive. Manifests may carry an RFC 3339 `expiresAt` timestamp; when present,
   `desktoprelease` refuses expired manifests (`KindManifestExpired`) to mitigate freeze attacks.
4. **Safe archive extraction in staging.** Downloaded archives are size-capped, verified by SHA-256
   against the signed feed entry before extraction, and extracted into an isolated staging directory
   that rejects path traversal (zip-slip), absolute paths, symlinks escaping staging, and special
   files before `desktoprelease.VerifyRelease` runs on the extracted release directory.
5. **Private HTTPS feed on Cloudflare (Worker + R2).** Releases are served over HTTPS from a private
   Cloudflare R2 bucket behind a thin Worker that checks a per-install read-only bearer token (or
   short-lived signed URLs) and emits `ETag`. No GitHub token is ever placed on the laptop.
6. **Split PostgreSQL 18 runtime from SIPGES app releases (follow-up slice).** Routine updates ship
   only the SIPGES app payload and reuse a shared `<root>/runtime/pg18-<version>` directory when the
   pinned PostgreSQL 18 version has not changed.

## Consequences

- **Easier:** Delivering a verified update to the user's laptop becomes a single admin click in the
  browser, with the same journaled backup and rollback guarantees proved in the Windows desktop drill.
- **Harder:** The operator must sign each published release offline with the Ed25519 key before
  uploading to R2, and renew the manifest before `expiresAt` passes. Windows Defender SmartScreen may
  still prompt on unsigned downloaded `.exe` binaries until Authenticode / Azure Trusted Signing is
  added.
- **Next work:** Tracked in `odd/tasks/desktop-remote-updates.md` (T1–T6). High-risk security and
  delivery slices (T2–T4) require focused unit tests and independent verification.

## Implementation notes (2026-12-10)

- **The machine variable wins over the scripts' folder.** The managed start scripts pass
  `<root>/releases` to the launcher, and an update never rewrites those scripts, so
  `SIPGES_DESKTOP_UPDATE_URL` takes precedence over `--releases` for every managed start.
  `SIPGES_DESKTOP_UPDATE_TOKEN` carries the bearer token. `--releases <https-url>` still works for a
  single start, and a machine without the variable keeps updating from the local folder (offline
  path unchanged).
- **Feed served from a dedicated private bucket.** `apps/hosting-cloudflare/wrangler.jsonc` binds
  `DESKTOP_UPDATES` to the private `sipges-desktop-updates` R2 bucket, and the Worker secret
  `DESKTOP_FEED_TOKEN` holds the token. Keys served: `desktop-updates/feed.json`,
  `desktop-updates/feed.sig`, `desktop-updates/releases/*.zip`. Without the secret or the binding
  the endpoint answers 503; a wrong token answers 401.
- **One read-only token for every install today.** Per-install tokens remain future work; rotating
  the token means changing the Worker secret and each machine's variable.

## Alternatives considered

- **GitHub Releases directly from the private repo:** rejected because it requires storing a GitHub
  token on the user's laptop.
- **Tauri Updater / Velopack / Electron auto-updater:** rejected because SIPGES already has a
  tested, pure-Go transactional updater with PostgreSQL 18 backup/rollback semantics and zero Node
  runtime; wrapping it in another shell would duplicate the hardest logic and add runtime weight.
- **Silent background auto-apply without clicking:** rejected because SIPGES runs SQL migrations on
  real user data in PostgreSQL 18; an explicit admin click guarantees no active edits are interrupted.
