#!/bin/sh
# Makes locafy-cli runnable from any folder on macOS and Linux, or undoes that
# change. It adds one marked block to the shell's start-up file; nothing else in
# that file is touched, and no administrator rights are needed.
#
# Usage:
#   sh scripts/locafy-path.sh          add the entry
#   sh scripts/locafy-path.sh --remove remove it again
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
bin="$root/bin"
start="# >>> locafy-cli path >>>"
end="# <<< locafy-cli path <<<"

case "${1:-}" in
    "") action=add ;;
    --remove|remove) action=remove ;;
    *) echo "usage: $0 [--remove]" >&2; exit 2 ;;
esac

# The file the user's shell reads when it starts.
#
# zsh reads .zshrc for an interactive shell, on macOS and Linux alike.
#
# bash differs by platform: on macOS Terminal starts bash as a login shell,
# which reads .bash_profile, then .bash_login, then .profile, and never .bashrc.
# Linux starts an interactive shell that reads .bashrc. Writing .bashrc on macOS
# would change nothing, so the login files come first there and an existing one
# is used before a new one is created.
platform=${LOCAFY_PLATFORM:-$(uname -s)}
shell_name=$(basename "${SHELL:-/bin/sh}")
if [ "$shell_name" = "zsh" ]; then
    rc="$HOME/.zshrc"
elif [ "$shell_name" = "bash" ] && [ "$platform" = "Darwin" ]; then
    if [ -f "$HOME/.bash_profile" ]; then
        rc="$HOME/.bash_profile"
    elif [ -f "$HOME/.bash_login" ]; then
        rc="$HOME/.bash_login"
    elif [ -f "$HOME/.profile" ]; then
        rc="$HOME/.profile"
    else
        rc="$HOME/.bash_profile"
    fi
elif [ "$shell_name" = "bash" ] && [ -f "$HOME/.bashrc" ]; then
    rc="$HOME/.bashrc"
else
    rc="$HOME/.profile"
fi

if [ ! -d "$bin" ]; then
    echo "There is no $bin folder. Build the CLI first: task build:cli" >&2
    exit 1
fi

# Remove any block this script added before, so a second run replaces a stale
# path instead of adding a second one.
if [ -f "$rc" ] && grep -qF "$start" "$rc"; then
    temp=$(mktemp)
    awk -v start="$start" -v end="$end" '
        $0 == start { skipping = 1; next }
        $0 == end   { skipping = 0; next }
        !skipping   { print }
    ' "$rc" > "$temp"
    cat "$temp" > "$rc"
    rm -f "$temp"
    had_block=1
else
    had_block=0
fi

if [ "$action" = "remove" ]; then
    if [ "$had_block" -eq 0 ]; then
        echo "locafy-cli is not in $rc; nothing to remove."
        exit 0
    fi
    echo "Removed the locafy-cli entry from $rc"
    echo "Open a new terminal, or run: . $rc"
    exit 0
fi

# A blank line separates the block from what is already there, so an empty
# start-up file stays empty until it holds something.
if [ -s "$rc" ]; then
    echo "" >> "$rc"
fi
{
    echo "$start"
    echo "export PATH=\"$bin:\$PATH\""
    echo "$end"
} >> "$rc"

echo "Added $bin to PATH in $rc"
echo "Open a new terminal, or run: . $rc"
echo "Then run: locafy-cli status"
echo "To undo: sh scripts/locafy-path.sh --remove"
