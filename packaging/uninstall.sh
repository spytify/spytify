#!/bin/sh
# Spytify's uninstaller for Linux and macOS, shipped in the tarball, the
# disk image and the macOS command-line zip. It stops spytifyd's login
# service, if `spytify-cli service install` set one up, then removes what
# Spytify keeps for your account: its settings, the window's preferences,
# its logs, crash logs and covers. Your recordings stay where they are, and
# so does the program: UNINSTALL.md says how to remove it.
#
#   sh uninstall.sh      asks first
#   sh uninstall.sh -y   does not ask
set -eu

yes=no
[ "${1:-}" = -y ] && yes=yes
if [ -z "${HOME:-}" ]; then
  echo "HOME is not set: nothing was removed." >&2
  exit 1
fi

# The folders, as Go's os.UserConfigDir and os.UserCacheDir, spytifyd's
# state folder (internal/target) and Fyne's preferences for the app ID
# org.spytify.ui find them.
os="$(uname -s)"
if [ "$os" = Darwin ]; then
  service="$HOME/Library/LaunchAgents/io.github.spytify.spytifyd.plist"
  set -- \
    "$HOME/Library/Application Support/Spytify" \
    "$HOME/Library/Application Support/spytify" \
    "$HOME/Library/Preferences/fyne/org.spytify.ui" \
    "$HOME/Library/Caches/spytify"
else
  service="$HOME/.config/systemd/user/spytifyd.service"
  config="${XDG_CONFIG_HOME:-$HOME/.config}"
  set -- \
    "$config/spytify" \
    "$config/fyne/org.spytify.ui" \
    "${XDG_STATE_HOME:-$HOME/.local/state}/spytify" \
    "${XDG_CACHE_HOME:-$HOME/.cache}/spytify"
fi

echo "Spytify's uninstaller stops spytifyd's login service, if there is one, and removes its settings, logs and caches:"
echo
for d; do
  echo "  $d"
done
echo
echo "Your recordings stay where they are. Quit Spytify before you go on."
echo
if [ "$yes" != yes ]; then
  printf 'Remove them? [y/N] '
  read -r answer || answer=
  case "$answer" in
  y | Y) ;;
  *)
    echo "Nothing was removed."
    exit 0
    ;;
  esac
fi

# The login service, as `spytify-cli service uninstall` removes it.
if [ "$os" = Darwin ]; then
  if [ -f "$service" ]; then
    /bin/launchctl bootout "gui/$(id -u)" "$service" 2>/dev/null || true
    rm -f "$service"
    echo "Removed spytifyd's login service."
  fi
elif command -v systemctl >/dev/null 2>&1; then
  # The packages' unit, or one in ~/.config/systemd/user.
  if systemctl --user --quiet is-enabled spytifyd.service 2>/dev/null; then
    systemctl --user disable --now spytifyd.service || true
    echo "Stopped spytifyd's login service."
  fi
  if [ -f "$service" ]; then
    rm -f "$service"
    systemctl --user daemon-reload 2>/dev/null || true
    echo "Removed $service."
  fi
fi

if command -v pgrep >/dev/null 2>&1 && { pgrep -x spytifyd >/dev/null || pgrep -x spytify-ui >/dev/null; }; then
  echo "Spytify is still running: quit it, then run this again." >&2
  exit 1
fi
for d; do
  rm -rf -- "$d"
done

echo "Done. To finish, remove the program:"
if [ "$os" = Darwin ]; then
  echo "  move Spytify from Applications to the Bin."
else
  echo "  sudo apt remove spytify or sudo dnf remove spytify for a package,"
  echo "  or delete the folder you extracted the tarball into."
fi
