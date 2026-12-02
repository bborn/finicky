#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")" && pwd)"
APP_SRC="$ROOT/build/Finicky.app"
BACKUP_DIR="$HOME/Library/Application Support/Finicky/backups"
TS="$(date '+%Y%m%d-%H%M%S')"
BACKUP_ARCHIVE="$BACKUP_DIR/Finicky-backup-${TS}.tar.gz"

if [ ! -d "$APP_SRC" ]; then
  echo "Error: built app not found at $APP_SRC" >&2
  exit 1
fi

echo "==> Verifying built bundle signature..."
codesign --verify --deep --strict "$APP_SRC"

if [ -d "/Applications/Finicky.app" ]; then
  mkdir -p "$BACKUP_DIR"
  echo "==> Backing up existing /Applications/Finicky.app to $BACKUP_ARCHIVE"
  tar -czf "$BACKUP_ARCHIVE" -C "/Applications" "Finicky.app"
fi

echo "==> Stopping any running Finicky instance..."
osascript -e 'tell application id "se.johnste.finicky" to quit' >/dev/null 2>&1 || true
for _ in $(seq 1 20); do
  if ! pgrep -x "Finicky" >/dev/null 2>&1; then
    break
  fi
  sleep 0.1
done
pkill -x "Finicky" >/dev/null 2>&1 || true

echo "==> Installing $APP_SRC -> /Applications/Finicky.app"
rm -rf "/Applications/Finicky.app"
ditto "$APP_SRC" "/Applications/Finicky.app"
xattr -cr "/Applications/Finicky.app" >/dev/null 2>&1 || true
codesign --force --deep --sign - "/Applications/Finicky.app"

LSREGISTER="/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
if [ -x "$LSREGISTER" ]; then
  echo "==> Refreshing LaunchServices registration..."
  "$LSREGISTER" -f "/Applications/Finicky.app" >/dev/null 2>&1 || true
fi

echo "==> Starting /Applications/Finicky.app..."
open -a "/Applications/Finicky.app"

echo "Done! Backup saved to: $BACKUP_ARCHIVE"
