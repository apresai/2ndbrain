# Release Playbook

The complete release mechanics for 2ndbrain: how the version is stamped across the three products, when a release must flag a reindex, and how the all-local release pipeline ships the CLI, the Obsidian plugin, and the signed, notarized macOS app. This document is the source of record for release process; `CLAUDE.md` points here.

## Versioning

Format: `major.minor.build`. Single source of truth: the `VERSION` file at the repo root. Each product consumes it as follows:

- **Go CLI**: `cli/Makefile` injects it via LDFLAGS into `internal/cli.Version`.
- **Swift app**: the build generates `app/Sources/SecondBrain/Version.swift` from it. Never edit that file by hand.
- **Obsidian plugin**: `manifest.json`, `package.json`, and `package-lock.json` are synced from it by `make version-plugin` (versions aligned from 0.8.0 onward). `scripts/release-all.sh` fails before tagging if the manifest drifts from `VERSION`. The sync refuses to lower the plugin version, because Obsidian and BRAT only see increases as updates.

Bump targets (root `Makefile`):

| Target | Effect |
|---|---|
| `make bump-build` | `0.1.0` → `0.1.1` |
| `make bump-minor` | `0.1.1` → `0.2.0` |
| `make bump-major` | `0.2.0` → `1.0.0` |
| `make set-version V=x.y.z` | Set an explicit version across all products (used for the one-time 0.8.0 alignment jump) |

Every bump target regenerates `Version.swift` and the plugin version files.

## Reindex-on-release flag (`IndexGeneration` / `EmbedGeneration`)

When a release changes indexing or embedding LOGIC (chunk boundaries, chunk-to-vector mapping, embedding purpose or pooling) but NOT the model, dimension, or DB schema, a user's existing index is silently stale: neither `VectorCompat`'s model/dim check nor the per-row content hash can detect it. Two monotonic counters in `cli/internal/vault/generation.go` are the release flag:

- Bump **`EmbedGeneration`** when the change needs a full re-embed (`2nb index --force-reembed`), because `vec_chunks` must be regenerated to match the rebuilt chunks.
- Bump **`IndexGeneration`** for an index-only change (`2nb index`).

The counters are stamped into the index DB's `meta` table on a full index or force-reembed (`vault.StampAfterIndex`) and compared at runtime by `vault.CheckIndexFreshness`, which surfaces `upgrade_reindex_recommended` / `upgrade_reembed_recommended` through `derivePortability`, so `vault status`, `ai status`, and `config doctor` all prompt the fix. Always prompt, never auto-spend.

`make check-index-generation` runs inside `make release-all` (before bumping or tagging) and fails if a watched indexing/embedding/resolution file changed since the last tag without a generation bump. Either bump the appropriate constant, or add a `Reindex-Not-Needed: <reason>` commit trailer when the change genuinely needs no reindex.

When you bump a generation, add a warning line to the CHANGELOG ("reindex recommended: `2nb index --force-reembed`") so it also lands in the release notes.

## Release channels

Both the CLI and the macOS app are published via Homebrew:

```bash
brew install apresai/tap/2nb                    # CLI only
brew install --cask apresai/tap/secondbrain     # macOS dashboard app (depends on CLI)
```

## Release contract (`.release.yaml`)

The machine-readable release contract lives in `.release.yaml` at the repo root: the front-door command, every product, and each product's install and verify command. It is what the `oss-release` skill reads to release and verify this repo. The skill encodes the invariants; `.release.yaml` encodes this project's implementation. A packaging change therefore updates the Makefile (and `.release.yaml` only if a channel or command changes), never the skill. Keep it in sync with the pipeline below.

## Pipeline

**`make release-all`** is the all-local front door: one command (canonical clone only; needs gitignored `scripts/sign.env`, `goreleaser`, `node`, `npm`, `create-dmg`, and authenticated `gh`) that runs preflight guards and the test gate, bumps (`BUMP=build|minor|major|none`), tags, runs GoReleaser locally for the CLI and `twonb.rb` formula, builds and uploads the Obsidian plugin, signs, notarizes, and publishes the app plus cask, and verifies all 7 release assets and tap versions match (`scripts/release-all.sh`). Releases do not depend on GitHub Actions, so hosted macOS runner capacity outages cannot block a release. The underlying steps remain available individually.

1. `make bump-build` (or `bump-minor` / `bump-major`): increment `VERSION`, regenerate `Version.swift`, sync the plugin version files.
2. `make release`: updates `CHANGELOG.md`, commits, tags `v<VERSION>`, pushes `main` and the tag. `scripts/update-changelog.sh` builds that entry from human-authored content wherever it exists, and only falls back to a commit summarizer when there is none. Hand-curated `[Unreleased]` entries are folded in as written; an explicit changes file (the optional second argument) is additive to them, both being human-authored. The summarizer runs ONLY when neither exists: it and curated entries describe the same commits, so letting both contribute produces one entry that says everything twice under duplicate headings, which is what shipped in 0.20.0. Whichever path supplies the content, `[Unreleased]` is reset to its placeholder and the entry is echoed back as written. Guarded by `tests/changelog-script-test.sh`, which runs in `make test` (so every `make release-all`) and `make test-release-script`.
3. **Local GoReleaser** (`scripts/release-all.sh`): runs `goreleaser release --clean` with hermetic test env vars (`GEMINI_API_KEY`, `GOOGLE_API_KEY`, and GCP project vars unset; `2NB_SKIP_KEYCHAIN=1`) and passes `gh auth token` as both `GITHUB_TOKEN` and `HOMEBREW_TAP_TOKEN`. Pure-Go `CGO_ENABLED=0` builds both `darwin/arm64` and `darwin/amd64`, publishes the GitHub release `v<VERSION>`, and updates `twonb.rb` in `apresai/homebrew-tap`. Skips automatically on resume if both CLI tarballs and `twonb.rb` already match `VERSION`.
4. **Local Obsidian plugin build and upload** (`scripts/release-all.sh`): runs `npm ci && npm run build` inside `plugins/obsidian-2ndbrain`, updates `versions.json`, uploads `manifest.json`, `main.js`, `styles.css`, and `versions.json` with `--clobber`, and restores `versions.json` (plus removes untracked `main.js`) via an `EXIT` trap so the tree stays clean.
5. `make release-app`: local macOS app build, Developer ID sign, notarization, DMG, and cask update. Detailed below.
6. `make release-local`: local CLI-only release (uses `gh auth token` and hermetic env unsets; no plugin, no app, no notarization).

### `make release-app` in detail

Runs `scripts/release-app-local.sh --publish`. Local only, after the CI release exists.

**Checkpointed and resumable.** State lives in `build/release-state-<VERSION>.json`. Every phase proves completion from the artifacts themselves (`stapler validate`), and pending notarization submission ids are persisted keyed to the artifact's sha256, so a re-run after any death (laptop sleep, killed shell, a notarytool crash) resumes in seconds: no rebuild, no re-upload. A changed artifact hash invalidates its pending submission, so a rebuilt bundle can never adopt a stale ticket.

- `RELEASE_NOWAIT=1` submits, records the submission id, and exits instead of blocking on Apple; re-run to continue.
- `make release-app-status` reports every phase plus Apple's live status for pending submissions, changing nothing.
- Submits pass `--no-s3-acceleration` (Apple's documented mitigation for flaky submits).
- A submit whose stdout is lost while the upload actually landed (a live-observed notarytool failure mode, distinct from the SIGBUS below) is recovered by adopting the newest matching submission from `notarytool history`.

**What the script does, in order:**

1. **Build.** Builds `SecondBrain.app`, which bundles the freshly-built, version-matched `2nb` CLI at `Contents/Resources/2nb` via the `build-app-release` → `build-cli` dependency. The script fails fast if the bundled `2nb --version` does not equal `VERSION`.
2. **Sign inside-out.** Developer ID-signs the **nested `2nb` binary first**, then the app, both with hardened runtime. The outer sign is not `--deep`, so the nested binary must be signed inside-out or notarization rejects it.
3. **Portable load-commands gate.** Fails the release if the app executable or the bundled `2nb` carries a dangling `LC_RPATH` / `LC_LOAD_DYLIB` that would resolve on the build Mac but not on a clean one. `swift build` bakes in an absolute Xcode-toolchain `LC_RPATH` (the documented SPM Gatekeeper footgun), which `build-app-release` strips before signing. The gate also verifies the bundled `2nb` carries the hardened-runtime flag.
4. **Notarize and staple the app.** Uses `notarytool`. The `notarize()` helper submits WITHOUT `--wait`, then polls `notarytool info` on the submission id, so it self-heals through the intermittent notarytool SIGBUS (Bus error 10 inside Apple's tool during the `--wait` status poll on the Xcode 26.x toolchain, which used to abort the release and force a manual `make release-app` re-run; a crashed poll just retries, with no re-upload).
5. **Sweep old local DMGs.** Removes prior local `SecondBrain-*.dmg` files from the gitignored `build/` dir (and the legacy repo-root location, plus the retired pre-0.9.x `.zip` format), EXCLUDING the current version's DMG, so a resume can never delete the artifact whose notarization it is continuing. Each release leaves a gitignored DMG under `build/` that is already uploaded to its GitHub release, so local copies otherwise accumulate; `make clean-dmg` sweeps ALL local DMGs on demand, current version included, and `make clean` includes it. The uploaded GitHub asset name stays the `SecondBrain-<VERSION>-arm64.dmg` basename, so the cask URL and the `release-all` verify are unaffected by the local path.
6. **Build the DMG.** A branded drag-to-Applications `SecondBrain-<VERSION>-arm64.dmg` via `scripts/make-dmg.sh` (uses `create-dmg`).
7. **Sign, notarize, and staple the DMG too.** Both the app and the DMG are stapled, per Apple distribution best practice: the app launches offline even after being dragged out of the DMG, and the downloaded `.dmg` passes Gatekeeper offline.
8. **Publish.** Uploads the DMG to release `v<VERSION>` and updates the cask `secondbrain.rb` (version and sha256) in the tap.

Signing config is read from `scripts/sign.env` (gitignored; template at `scripts/sign.env.example`); the private key stays in the keychain / cert store. Requires `create-dmg` (`brew install create-dmg`).

### Key files

`.goreleaser.yaml`, `scripts/release-all.sh`, `scripts/release-app-local.sh`, `build/release-state-<VERSION>.json` (gitignored per-version checkpoint state: pending notarization submission ids keyed to artifact sha256), `scripts/make-dmg.sh` (branded DMG builder, shared with `make package-app`), `app/Resources/dmg-background.{svg,png}` (the installer window art), `scripts/sign.env.example`, `casks/secondbrain.rb.tmpl` (with `CASK_VERSION` / `CASK_SHA256` tokens), `scripts/update-changelog.sh`, `CHANGELOG.md`.

### Auth and signing

Releases run locally using your authenticated `gh` session (`gh auth token`, with `repo` access to `apresai/2ndbrain` and `apresai/homebrew-tap`) for GoReleaser, release asset uploads, and tap updates. No release or signing secrets live in GitHub Actions.

## Distribution model

The macOS app is distributed as an arm64 **Developer ID-signed, Apple-notarized** `.dmg` (a branded drag-to-Applications installer; the enclosed `.app` is itself signed, notarized, and stapled), so it launches with no Gatekeeper prompt, both as a direct download and when Homebrew's cask install quarantines it.

**The app bundles its own version-matched `2nb` CLI** at `Contents/Resources/2nb` (signed and notarized with the app), and `CLIPath.resolve()` prefers it, so the app's AI, indexing, and lint calls always run a CLI that matches the app. This eliminates the "0.5.8 re-embed" drift, where a cask upgrade bumped the app but left an older Homebrew `2nb`.

**Bundled-CLI Gatekeeper caveat.** A standalone Mach-O **cannot carry its own stapled notarization ticket** (an Apple limitation). So when an install quarantines the bundle (a browser download, or `brew install --cask`, which copies via `ditto` and propagates `com.apple.quarantine` to every nested file), the quarantined `2nb` would need an *online* notarization check when the app spawns it, and a failing or offline check makes Gatekeeper deny it with "Apple could not verify '2nb' is free of malware ... Move to Trash", which breaks the whole app. To prevent this, the app strips `com.apple.quarantine` from its bundled `2nb` at launch via `CLIPath.prepareBundledCLI()` (in `AppDelegate.applicationDidFinishLaunching`, before the first CLI spawn; safe for the signature, which excludes `com.apple.*` xattrs). Immediate manual unblock for an already-installed copy:

```bash
xattr -dr com.apple.quarantine /Applications/SecondBrain.app
```

The cask still `depends_on formula: "apresai/tap/twonb"` so the **terminal and the Obsidian plugin** have a `2nb` on PATH. A cask upgrade does not bump that formula, so the app's Home banner still nudges to `brew upgrade` it, but the app itself no longer depends on it.
