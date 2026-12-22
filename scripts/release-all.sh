#!/usr/bin/env bash
# release-all: the one-command all-local unified release. Version-aligns and
# ships the CLI (Homebrew formula), the Obsidian plugin (release assets), and
# the macOS app (notarized cask) in a single run without GitHub Actions:
#
#   bump -> changelog/tag/push -> local GoReleaser (CLI + twonb.rb)
#        -> Obsidian plugin upload -> sign/notarize/publish app -> verify
#
# Usage (from the canonical clone; worktrees lack the gitignored sign.env):
#   make release-all                 # bump-build, full release
#   make release-all BUMP=minor      # minor bump
#   make release-all BUMP=none       # release the current VERSION as-is
#                                    # (e.g. after `make set-version V=0.8.0`)
#   SKIP_TESTS=1 make release-all    # skip the Go test gate (re-runs only)
set -euo pipefail

BUMP="${BUMP:-build}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

die() {
  echo "error: $*" >&2
  exit 1
}

# --- preflight ---------------------------------------------------------------
echo "==> Preflight"

[ -f scripts/sign.env ] || die "scripts/sign.env not found. Run from the canonical clone (worktrees don't carry gitignored signing config); template: scripts/sign.env.example"

command -v create-dmg >/dev/null 2>&1 || die "create-dmg not found (needed to build the installer DMG). Install: brew install create-dmg"
command -v goreleaser >/dev/null 2>&1 || die "goreleaser not found (needed to build and publish the CLI). Install: brew install goreleaser"
command -v node >/dev/null 2>&1 || die "node is required (reads the plugin manifest and builds the Obsidian plugin)"
command -v npm >/dev/null 2>&1 || die "npm is required (builds the Obsidian plugin)"

BRANCH=$(git rev-parse --abbrev-ref HEAD)
[ "$BRANCH" = "main" ] || die "releases run from main (currently on $BRANCH)"

# A clean tree, except: uncommitted VERSION-file changes are the expected
# state right after `make set-version` (the BUMP=none flow) and are committed
# by `make release` exactly like a bump's output. Anything else must be
# committed or stashed first.
ALLOWED_DIRTY="VERSION app/Sources/SecondBrain/Version.swift plugins/obsidian-2ndbrain/manifest.json plugins/obsidian-2ndbrain/package.json plugins/obsidian-2ndbrain/package-lock.json"
while IFS= read -r f; do
  [ -z "$f" ] && continue
  case " $ALLOWED_DIRTY " in
    *" $f "*) ;;
    *) die "working tree has uncommitted changes ($f); commit or stash first" ;;
  esac
done <<EOF_DIRTY
$(git diff --name-only HEAD)
EOF_DIRTY

git fetch origin main --quiet
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || die "main is not in sync with origin/main; pull or push first"

gh auth status >/dev/null 2>&1 || die "gh is not authenticated (gh auth login)"
TOKEN="$(gh auth token 2>/dev/null || true)"
[ -n "$TOKEN" ] || die "gh auth token returned empty; run gh auth login"

echo "==> Release guards (skills sync + index generation)"
make check-skills-sync
make check-index-generation

if [ "${SKIP_TESTS:-}" != "1" ]; then
  echo "==> Test gate (make test: doc gates + Go tests); SKIP_TESTS=1 to skip on re-runs"
  make test
else
  echo "==> Test gate SKIPPED (SKIP_TESTS=1)"
fi

# --- bump ---------------------------------------------------------------------
case "$BUMP" in
  build|minor|major)
    echo "==> Bumping version ($BUMP)"
    make "bump-$BUMP"
    ;;
  none)
    echo "==> BUMP=none: releasing current VERSION as-is"
    ;;
  *)
    die "BUMP must be build|minor|major|none (got '$BUMP')"
    ;;
esac

VERSION=$(tr -d '\n' < VERSION)
echo "==> Releasing v${VERSION}"

# Version-parity across products (also catches BUMP=none with a desynced
# manifest before anything is tagged).
MANIFEST_VERSION=$(node -p "require('./plugins/obsidian-2ndbrain/manifest.json').version")
[ "$MANIFEST_VERSION" = "$VERSION" ] || die "plugin manifest ($MANIFEST_VERSION) != VERSION ($VERSION). Run 'make version-plugin' (it refuses downgrades; see set-version)."

# --- changelog, commit, tag, push --------------------------------------------
# Resume support: a previous run that failed after tagging (a GoReleaser error,
# plugin upload issue, or notarization hiccup in release-app) left tag
# v$VERSION at HEAD. In that case skip the tag step and continue idempotently.
if git rev-parse -q --verify "refs/tags/v${VERSION}" >/dev/null; then
  if [ "$(git rev-parse "v${VERSION}^{commit}")" = "$(git rev-parse HEAD)" ]; then
    echo "==> Tag v${VERSION} already exists at HEAD; resuming a previous run (skipping tag/push)"
  else
    die "tag v${VERSION} exists but does not point at HEAD; bump to a new version"
  fi
else
  make release
fi

# --- local CLI release via GoReleaser (binaries + release + twonb.rb) --------
echo "==> Checking whether CLI release v${VERSION} is already published"
EXISTING_ASSETS=$(gh release view "v${VERSION}" --json assets --jq '[.assets[].name] | join(" ")' 2>/dev/null || true)
EXISTING_FORMULA=$(gh api -H "Accept: application/vnd.github.raw" repos/apresai/homebrew-tap/contents/twonb.rb 2>/dev/null | grep -m1 -oE '[0-9]+\.[0-9]+\.[0-9]+' || true)

CLI_READY=1
for cli_asset in \
  "2nb_${VERSION}_Darwin_arm64.tar.gz" \
  "2nb_${VERSION}_Darwin_x86_64.tar.gz"; do
  case " $EXISTING_ASSETS " in
    *" $cli_asset "*) ;;
    *) CLI_READY=0 ;;
  esac
done
if [ "$EXISTING_FORMULA" != "$VERSION" ]; then
  CLI_READY=0
fi

if [ "$CLI_READY" = "1" ]; then
  echo "==> CLI release v${VERSION} and twonb.rb already published; skipping GoReleaser"
else
  echo "==> Running GoReleaser locally (CLI binaries + GitHub release + twonb.rb)"
  (
    GORELEASER_ARGS=(release --clean)
    [ "${SKIP_TESTS:-}" = "1" ] && GORELEASER_ARGS+=(--skip=before)
    env -u GEMINI_API_KEY -u GOOGLE_API_KEY -u GOOGLE_APPLICATION_CREDENTIALS \
        -u GOOGLE_CLOUD_PROJECT -u GCLOUD_PROJECT -u CLOUDSDK_CORE_PROJECT \
        2NB_SKIP_KEYCHAIN=1 \
        GITHUB_TOKEN="$TOKEN" HOMEBREW_TAP_TOKEN="$TOKEN" \
        goreleaser "${GORELEASER_ARGS[@]}"
  )
fi

# --- local Obsidian plugin build and upload (idempotent via --clobber) -------
echo "==> Building and uploading Obsidian plugin assets for v${VERSION}"
(
  cleanup_plugin() {
    cd "$REPO_ROOT"
    git checkout -- plugins/obsidian-2ndbrain/versions.json >/dev/null 2>&1 || true
    git ls-files --error-unmatch plugins/obsidian-2ndbrain/main.js >/dev/null 2>&1 || rm -f plugins/obsidian-2ndbrain/main.js
  }
  trap cleanup_plugin EXIT

  cd "$REPO_ROOT/plugins/obsidian-2ndbrain"
  npm ci
  npm run build
  node -e "const m=require('./manifest.json');const fs=require('fs');let v={};try{v=require('./versions.json')}catch(e){}v[m.version]=m.minAppVersion;fs.writeFileSync('versions.json', JSON.stringify(v,null,2)+'\n')"

  cd "$REPO_ROOT"
  gh release upload "v${VERSION}" \
    plugins/obsidian-2ndbrain/manifest.json \
    plugins/obsidian-2ndbrain/main.js \
    plugins/obsidian-2ndbrain/styles.css \
    plugins/obsidian-2ndbrain/versions.json \
    --clobber
)

# --- local macOS app: sign, notarize, publish app + cask ---------------------
echo "==> macOS app: sign, notarize, publish (make release-app)"
make release-app

# --- verify ------------------------------------------------------------------
echo "==> Verifying release v${VERSION}"
ASSETS=$(gh release view "v${VERSION}" --json assets --jq '[.assets[].name] | join(" ")')
for needed in \
  "2nb_${VERSION}_Darwin_arm64.tar.gz" \
  "2nb_${VERSION}_Darwin_x86_64.tar.gz" \
  "manifest.json" "main.js" "styles.css" "versions.json" \
  "SecondBrain-${VERSION}-arm64.dmg"; do
  case " $ASSETS " in
    *" $needed "*) ;;
    *) die "release asset missing: $needed (have: $ASSETS)" ;;
  esac
done

FORMULA_VERSION=$(gh api -H "Accept: application/vnd.github.raw" repos/apresai/homebrew-tap/contents/twonb.rb | grep -m1 -oE '[0-9]+\.[0-9]+\.[0-9]+' || true)
CASK_VERSION=$(gh api -H "Accept: application/vnd.github.raw" repos/apresai/homebrew-tap/contents/Casks/secondbrain.rb | grep -m1 -oE '[0-9]+\.[0-9]+\.[0-9]+' || true)
[ "$FORMULA_VERSION" = "$VERSION" ] || die "tap formula version ($FORMULA_VERSION) != ${VERSION}"
[ "$CASK_VERSION" = "$VERSION" ] || die "tap cask version ($CASK_VERSION) != ${VERSION}"

echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "  v${VERSION} released: CLI + plugin + app, all aligned."
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "  brew upgrade apresai/tap/twonb"
echo "  brew upgrade --cask apresai/tap/secondbrain"
echo "  2nb plugin install   (or update via BRAT)"
