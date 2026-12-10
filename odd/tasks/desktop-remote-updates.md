# Desktop Remote Signed Updates

Feature: remote HTTPS signed update feed for the Go desktop launcher (ADR 0037), reusing `desktoprelease`, `desktopupdate`, and `DesktopUpdateNotice`.
Branch: `feat/desktop-remote-updates` (from `origin/main` `49a8249a`).

## Specs

- S1: Owner request (2026-12-10): «muy bien algo que se me ha ocurrido es que todo este sincronizado por ejemplo como hace herdr-app para auto-actualizarse o seleccionar un botton y actualizar todo la app , se reinicia y mas casi de forma automatica asi debe ser el proyecto sipges , cuestiona con informacion actualizada e la web 2026 diciembre» and «yes te autorizo todo and continue».
- S2: ADR 0037 §1–§2 — Reuse `desktoprelease`, `desktopupdate`, and `DesktopUpdateNotice`. Background HTTPS polling with `ETag`/`If-None-Match` stages a verified release directory; only an authenticated `admin` click applies it, backs up data, runs migrations, and restarts on the same port.
- S3: ADR 0037 §3 — Offline Ed25519 signature verification against the installed version's pinned `update-public-key.pem` before parsing or extracting. Optional `expiresAt` RFC 3339 timestamp in `release.json` (and feed manifest) is enforced to reject expired manifests (`KindManifestExpired`), while keeping backward compatibility with local releases without `expiresAt`.
- S4: ADR 0037 §4 — `desktopfeed` downloads over HTTPS, enforces archive size cap, verifies SHA-256 against the signed feed manifest before extraction, extracts safely into an isolated staging folder (rejecting path traversal / zip-slip, absolute paths, symlinks escaping staging, and special files), and verifies the extracted release with `desktoprelease.VerifyRelease`.
- S5: ADR 0037 §5 — Private Cloudflare Worker + R2 release feed with per-install read-only bearer token and `ETag` (no GitHub token on the laptop).
- S6: ADR 0037 §6 — Split PostgreSQL 18 runtime bundle from SIPGES app releases so routine updates stay ~15–25 MB.

## Tasks

- T1 [x] — S1, S2, S3, S4, S5, S6: ADR 0037 (`docs/adr/0037-desktop-remote-signed-updates.md`, `docs/adr/README.md`) and this ODD plan. Route: inline. Commit: `23b29911`.
- T2 [x] — S3: Add optional `expiresAt` RFC 3339 validation and `KindManifestExpired` refusal in `apps/api-go/internal/platform/desktoprelease` with unit tests (TDD). High risk (security/contract): own commit + independent verifier PASS. Route: inline. Commit: `c566035a`.
- T3 [x] — S2, S3, S4: Implement `apps/api-go/internal/platform/desktopfeed` (HTTPS feed client with `ETag`/`If-None-Match` and bearer token, offline Ed25519 feed signature + `expiresAt` check, SHA-256 + size-capped download, safe two-pass zip extraction rejecting zip-slip/chained symlinks/zip-bombs, full `desktoprelease.VerifyRelease` check) with unit tests against synthetic `httptest.Server`. High risk (security/delivery): own commit + independent verifier PASS after fixing chained-symlink & timeout findings. Route: inline. Commit: `2d947c15`.
- T4 [x] — S2, S4: Wire `desktopfeed` into `apps/api-go/cmd/sipges-desktop` behind explicit `--releases <https-url>` / `SIPGES_DESKTOP_UPDATE_URL` while preserving local-folder fallback, `stillVerified` local re-check, env secret isolation, and `DesktopUpdateNotice` 1-click flow. High risk (delivery): own commit + independent verifier finding (`stillVerified` dispatch) fixed and tested. Route: inline. Commit: `e3bf7c0d`.
- T5 [x] — S6: Split PostgreSQL 18 runtime into shared `<root>/runtime/pg18-<ver>` so routine app updates ship only SIPGES binaries and web assets (`resolveSharedPGBin` with `pg18-runtime.txt` pin, newest fallback, symlink & traversal guards, unit tests). Route: inline. Commit: `3833117b`.
- T6 [x] — S5: Cloudflare Worker + R2 private feed endpoint (`/desktop-updates/*` behind Bearer token + `ETag`/`304`, Vitest 5/5), plus offline Ed25519 feed signer CLI (`apps/api-go/cmd/sipges-feed-sign`) proved round-trip with `desktopfeed.FetchUpdate`. Route: inline. Commit: `483a484b`.

## Log

- L1 (2026-12-10): Owner: «muy bien algo que se me ha ocurrido es que todo este sincronizado por ejemplo como hace herdr-app para auto-actualizarse o seleccionar un botton y actualizar todo la app , se reinicia y mas casi de forma automatica asi debe ser el proyecto sipges , cuestiona con informacion actualizada e la web 2026 diciembre» → «yes te autorizo todo and continue».
- L2 (2026-12-10): T1 completed (`23b29911`). Created ADR 0037 and this ODD plan on clean worktree `.worktrees/desktop-remote-updates` from `origin/main` (`49a8249a`).
- L3 (2026-12-10): T2 (`c566035a`), T3 (`2d947c15`), T4 (`e3bf7c0d`) completed and verified with `go test -race` + `go vet`. Independent Security Verifier caught (1) chained-symlink escape in `extractZipSafe`, (2) 30s total client timeout on archive downloads, and (3) `stillVerified` local-dir dispatch in `managed.go`; all fixed with regression tests.
- L4 (2026-12-10): T5 (`3833117b`) and T6 (`483a484b`) completed. Verified with `go test -race` (`desktoprelease`, `desktopfeed`, `sipges-feed-sign`, `sipges-desktop`), `go vet`, Vitest (`desktop-feed.test.ts` 5/5), and Prettier `--check`. All T1–T6 closed on `feat/desktop-remote-updates`; live R2 bucket binding & deploy await owner authorization.
