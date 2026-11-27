#!/bin/bash
# Build DroidYard's installer package (.pkg).
#
#   ./packaging/build-pkg.sh
#
# Output: output/DroidYard-<version>.pkg, where <version> is const Version in
# droidyard.go (for example 0.1.0-dev1).
#
# Default: an UNSIGNED dev build (SIGN_PKG=false). Nothing is signed or
# notarized. Install it on this Mac with:
#   sudo installer -pkg output/DroidYard-<version>.pkg -target /
#
# Signed:           SIGN_PKG=true ./packaging/build-pkg.sh
#   Signs the binary and the package with the newest valid Developer ID
#   Application and Installer identities in the keychain (lib-signing.sh).
#   Fails early if either is missing.
# Signed and notarized:  SIGN_PKG=true NOTARIZE=true ./packaging/build-pkg.sh
#   Submits to Apple with the notarytool keychain profile "DroidYardNotarize",
#   then staples the ticket and checks it with spctl. Store the profile once, in
#   Terminal, with:
#     xcrun notarytool store-credentials DroidYardNotarize
#   It prompts for the Apple ID, team ID and app-specific password, and nothing
#   is printed or written to disk in plain text. Fails early if the profile is
#   missing. Set NOTARY_PROFILE=<name> to use another stored profile.
#
# Build environment: Go at /usr/local/go/bin (added to PATH when present). The
# binary is built for darwin/arm64 with CGO_ENABLED=0, -trimpath and -s -w.
# -buildvcs=false keeps the build from failing on a repo without commits.
#
# Payload (the whole package):
#   /Library/Application Support/DroidYard/droidyard       (the binary)
# packaging/scripts/postinstall then links /usr/local/bin/droidyard and writes
# and loads the per-user LaunchAgent com.droidyard.agent.
set -euo pipefail

# Do not copy resource forks or extended attributes into the package.
export COPYFILE_DISABLE=1
if [ -d /usr/local/go/bin ]; then export PATH="$PATH:/usr/local/go/bin"; fi

cd "$(dirname "$0")/.."   # repo root
REPO="$(pwd)"

PKG_ID="com.droidyard.pkg"
APP_DIR="Library/Application Support/DroidYard"
NOTARY_PROFILE="${NOTARY_PROFILE:-DroidYardNotarize}"

VERSION=$(sed -n 's/^const Version = "\(.*\)"/\1/p' droidyard.go)
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
    echo "error: could not read a version such as 0.1.0-dev1 from droidyard.go" >&2
    exit 1
fi

SIGN_PKG="${SIGN_PKG:-false}"
NOTARIZE="${NOTARIZE:-false}"
case "$SIGN_PKG" in true|false) ;; *) echo "error: SIGN_PKG must be true or false" >&2; exit 1 ;; esac
case "$NOTARIZE" in true|false) ;; *) echo "error: NOTARIZE must be true or false" >&2; exit 1 ;; esac
if [ "$NOTARIZE" = true ] && [ "$SIGN_PKG" != true ]; then
    echo "error: NOTARIZE=true needs SIGN_PKG=true (only a signed package can be notarized)" >&2
    exit 1
fi

# ---- Identities and notary profile (signed builds only) ----------------------
APP_SIGN_ID=""
PKG_SIGN_ID=""
if [ "$SIGN_PKG" = true ]; then
    # Picks the SHA-1 hash of the newest valid identity. See lib-signing.sh.
    source "$REPO/packaging/lib-signing.sh"
    pick_developer_id_identity Application; APP_SIGN_ID="$PICKED_IDENTITY"
    pick_developer_id_identity Installer;   PKG_SIGN_ID="$PICKED_IDENTITY"
    if [ -z "$APP_SIGN_ID" ]; then
        echo "error: no valid 'Developer ID Application' identity (certificate and private key) in the keychain" >&2
        exit 1
    fi
    if [ -z "$PKG_SIGN_ID" ]; then
        echo "error: no valid 'Developer ID Installer' identity (certificate and private key) in the keychain" >&2
        exit 1
    fi
    echo "==> Signing enabled"
    echo "    Application: $(describe_signing_identity "$APP_SIGN_ID")"
    echo "    Installer:   $(describe_signing_identity "$PKG_SIGN_ID")"
fi

if [ "$NOTARIZE" = true ]; then
    if ! xcrun notarytool history --keychain-profile "$NOTARY_PROFILE" >/dev/null 2>&1; then
        cat >&2 <<EOF
error: no usable notarytool keychain profile named "$NOTARY_PROFILE".
  Store it once, in Terminal (it prompts; nothing is printed):
    xcrun notarytool store-credentials $NOTARY_PROFILE
  Then run this build again. The check above needs network access to Apple.
EOF
        exit 1
    fi
    echo "==> Notarization enabled (keychain profile: $NOTARY_PROFILE)"
fi

OUT="$REPO/output/DroidYard-${VERSION}.pkg"
mkdir -p "$REPO/output"
if [ "$SIGN_PKG" = true ]; then
    echo "==> Signed build of DroidYard ${VERSION}"
else
    echo "==> UNSIGNED dev build of DroidYard ${VERSION} (SIGN_PKG is not true)"
fi

# ---- Binary -----------------------------------------------------------------
BUILD="$(mktemp -d)"
PAYLOAD_MOUNT=""
cleanup() {
    if [ -n "$PAYLOAD_MOUNT" ]; then hdiutil detach -quiet "$PAYLOAD_MOUNT" 2>/dev/null || true; fi
    rm -rf "$BUILD"   # our own temporary folder only
}
trap cleanup EXIT

echo "==> Building droidyard (darwin/arm64)"
(
    cd "$REPO"
    CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build \
        -trimpath -buildvcs=false -ldflags "-s -w" \
        -o "$BUILD/droidyard" ./cmd/droidyard
)

if [ "$SIGN_PKG" = true ]; then
    echo "==> Signing the binary"
    codesign --force --options runtime --timestamp --sign "$APP_SIGN_ID" "$BUILD/droidyard"
    codesign --verify --verbose "$BUILD/droidyard"
fi

# ---- Payload and scripts ----------------------------------------------------
echo "==> Assembling payload"
ROOT="$BUILD/root"
install -d "$ROOT/$APP_DIR"
install -m 755 "$BUILD/droidyard" "$ROOT/$APP_DIR/droidyard"
xattr -rc "$ROOT" 2>/dev/null || true

# Some managed Macs attach com.apple.provenance, which xattr cannot remove. pkgbuild
# would then write ._ AppleDouble entries into the payload. Stage the payload
# through a read-only UDF image instead (the same workaround as Tart Oven).
PKG_ROOT="$ROOT"
if [ -n "$(xattr -lr "$ROOT" 2>/dev/null)" ]; then
    echo "==> Re-staging payload without extended attributes"
    PAYLOAD_IMAGE="$BUILD/payload.iso"
    PAYLOAD_MOUNT="$BUILD/payload-root"
    mkdir -p "$PAYLOAD_MOUNT"
    hdiutil makehybrid -quiet -o "$PAYLOAD_IMAGE" "$ROOT" -udf -udf-volume-name DROIDYARD_PAYLOAD
    hdiutil attach -quiet -nobrowse -mountpoint "$PAYLOAD_MOUNT" "$PAYLOAD_IMAGE"
    PKG_ROOT="$PAYLOAD_MOUNT"
fi

chmod +x "$REPO/packaging/scripts/postinstall"

# ---- Package ----------------------------------------------------------------
# A component package is enough here: the install needs no minimum macOS
# version, so no distribution.xml is used.
PKG_SIGN_ARGS=()
if [ "$SIGN_PKG" = true ]; then
    PKG_SIGN_ARGS=(--sign "$PKG_SIGN_ID")
fi

echo "==> Running pkgbuild"
pkgbuild \
    --root "$PKG_ROOT" \
    --identifier "$PKG_ID" \
    --version "$VERSION" \
    --scripts "$REPO/packaging/scripts" \
    --install-location "/" \
    ${PKG_SIGN_ARGS[@]+"${PKG_SIGN_ARGS[@]}"} \
    "$OUT"

# ---- Checks on the built package --------------------------------------------
PAYLOAD_FILES=$(pkgutil --payload-files "$OUT")
if printf '%s\n' "$PAYLOAD_FILES" | grep -Eq '(^|/)\._'; then
    echo "error: package payload contains AppleDouble entries:" >&2
    printf '%s\n' "$PAYLOAD_FILES" | grep -E '(^|/)\._' >&2
    rm -f "$OUT"   # the package this run just wrote; it is not usable
    exit 1
fi
REQUIRED_FILE="./$APP_DIR/droidyard"
if ! printf '%s\n' "$PAYLOAD_FILES" | grep -Fqx "$REQUIRED_FILE"; then
    echo "error: package payload is missing $REQUIRED_FILE" >&2
    rm -f "$OUT"
    exit 1
fi

if [ -n "$PAYLOAD_MOUNT" ]; then
    hdiutil detach -quiet "$PAYLOAD_MOUNT"
    PAYLOAD_MOUNT=""
fi

if [ "$NOTARIZE" = true ]; then
    echo ""
    echo "==> Submitting for notarization"
    xcrun notarytool submit "$OUT" --keychain-profile "$NOTARY_PROFILE" --wait

    echo "==> Stapling notarization ticket"
    xcrun stapler staple "$OUT"
    xcrun stapler validate "$OUT"
    spctl -a -vv -t install "$OUT"
fi

if [ "$SIGN_PKG" = true ]; then
    pkgutil --check-signature "$OUT"
fi

SIZE=$(wc -c < "$OUT" | tr -d ' ')
SHA=$(shasum -a 256 "$OUT" | awk '{print $1}')
echo ""
echo "==> Built $OUT"
echo "    size:   $SIZE bytes"
echo "    sha256: $SHA"
