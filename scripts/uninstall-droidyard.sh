#!/bin/bash
#
# uninstall-droidyard.sh
#
# Removes DroidYard from this Mac:
#   - stops the LaunchAgent (com.droidyard.agent) and the server it runs
#   - removes the LaunchAgent plist, the /usr/local/bin/droidyard link (only if
#     it points at the app), the app folder, the server log and the installer
#     receipt
#
# Your data folder (~/Library/Application Support/DroidYard: settings, the
# Android SDK and the system images) is kept unless you say otherwise. The
# script asks first. Without a terminal it keeps the data.
#
# How to run it
#   Terminal:  sudo ./scripts/uninstall-droidyard.sh           asks before each step
#              sudo ./scripts/uninstall-droidyard.sh --yes     no question about the app
#              sudo ./scripts/uninstall-droidyard.sh --delete-data
#                                                             also removes the data folder
#   It acts on the Mac's logged-in user (or the user who ran sudo).
#
# DROIDYARD_INSTALL_ROOT is for the test suite only. It moves every path under
# that folder, and then root is not required. Never set it on a real Mac.
#
# This script is not part of the installer package.
set -euo pipefail

LABEL="com.droidyard.agent"
PKG_ID="com.droidyard.pkg"
APP_DIR="/Library/Application Support/DroidYard"
APP_BIN="$APP_DIR/droidyard"
LINK="/usr/local/bin/droidyard"

PREFIX="${DROIDYARD_INSTALL_ROOT:-}"

ASSUME_YES=false
DELETE_DATA=false
for arg in "$@"; do
    case "$arg" in
        --yes|-y)      ASSUME_YES=true ;;
        --delete-data) DELETE_DATA=true ;;
        -h|--help)     echo "Usage: sudo $0 [--yes] [--delete-data]"; exit 0 ;;
        *) echo "Unknown option: $arg" >&2; exit 2 ;;
    esac
done

if [ -z "$PREFIX" ] && [ "$(id -u)" -ne 0 ]; then
    echo "This script must run as root. Try: sudo $0"
    exit 1
fi

# ---- Who and where ----------------------------------------------------------
USER_NAME="${SUDO_USER:-$(stat -f%Su /dev/console 2>/dev/null || true)}"
case "$USER_NAME" in
    ""|root|loginwindow|_mbsetupuser) echo "No logged-in user found. Run this with sudo from the user's Terminal."; exit 1 ;;
esac
USER_ID=$(id -u "$USER_NAME")
if [ -n "$PREFIX" ]; then
    USER_HOME="$PREFIX/Users/$USER_NAME"
else
    USER_HOME=$(dscl . -read "/Users/$USER_NAME" NFSHomeDirectory 2>/dev/null | awk '{print $2}' || true)
    [ -n "$USER_HOME" ] || USER_HOME="/Users/$USER_NAME"
fi

APP="$PREFIX$APP_DIR"
APP_EXE="$PREFIX$APP_BIN"
LINK_PATH="$PREFIX$LINK"
PLIST="$USER_HOME/Library/LaunchAgents/$LABEL.plist"
LOG="$USER_HOME/Library/Logs/DroidYard.log"
DATA="$USER_HOME/Library/Application Support/DroidYard"

# ---- Helpers ----------------------------------------------------------------
remove() {
    if [ -e "$1" ] || [ -L "$1" ]; then
        rm -rf -- "$1" && echo "Removed: $1"
    fi
    return 0
}

# ---- Plan -------------------------------------------------------------------
cat <<EOF
DroidYard uninstall (user: $USER_NAME)

  Will stop the server and remove:
    $PLIST
    $LINK_PATH   (only if it links to the app)
    $APP
    $LOG
    the installer receipt $PKG_ID

  Kept unless you say otherwise:
    $DATA

EOF

if [ "$ASSUME_YES" != true ]; then
    read -r -p "Continue? [y/N] " answer || answer=""
    case "$answer" in y|Y) ;; *) echo "Nothing done."; exit 0 ;; esac
fi

# ---- Do it ------------------------------------------------------------------
launchctl bootout "gui/$USER_ID/$LABEL" 2>/dev/null || true
pkill -f "$APP_EXE" 2>/dev/null || true   # a server started by hand, outside launchd

remove "$PLIST"

# Only our own link: a link someone else made to another file stays.
if [ -L "$LINK_PATH" ] && [ "$(readlink "$LINK_PATH")" = "$APP_BIN" ]; then
    remove "$LINK_PATH"
fi

remove "$APP"
remove "$LOG"

# The receipt is a real-system record, so a test run never forgets it.
if [ -z "$PREFIX" ]; then
    if pkgutil --forget "$PKG_ID" >/dev/null 2>&1; then
        echo "Forgot installer receipt: $PKG_ID"
    fi
fi

# ---- Data folder ------------------------------------------------------------
if [ -e "$DATA" ]; then
    answer="n"
    if [ "$DELETE_DATA" = true ]; then
        answer="y"
    else
        echo ""
        echo "Your data folder is still at $DATA"
        echo "(settings, the Android SDK, system images, server.log)."
        read -r -p "Delete it too? This cannot be undone. [y/N] " answer || answer="n"
    fi
    case "$answer" in
        y|Y) remove "$DATA" ;;
        *)   echo "Kept: $DATA" ;;
    esac
fi

echo "Done."
exit 0
