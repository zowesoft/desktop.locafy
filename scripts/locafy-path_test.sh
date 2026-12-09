#!/bin/sh
# Checks which start-up file scripts/locafy-path.sh writes, for each shell and
# platform the script supports. It runs entirely in a temporary home folder, so
# it never touches the real one. LOCAFY_PLATFORM stands in for uname, which is
# how the macOS bash case is checked on a Linux machine or in CI.
#
# Usage: sh scripts/locafy-path_test.sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
script="$root/scripts/locafy-path.sh"
failures=0

fail() {
    echo "FAIL: $1" >&2
    failures=$((failures + 1))
}

# expect <label> <platform> <shell> <file to prepare> <file expected>
expect() {
    label=$1
    platform=$2
    shell=$3
    prepare=$4
    want=$5

    home=$(mktemp -d)
    if [ -n "$prepare" ]; then
        : > "$home/$prepare"
    fi
    SHELL="/bin/$shell" LOCAFY_PLATFORM="$platform" HOME="$home" \
        sh "$script" > /dev/null
    if [ ! -f "$home/$want" ]; then
        fail "$label: wrote no $want"
    elif ! grep -q "locafy-cli path >>>" "$home/$want"; then
        fail "$label: $want has no block"
    else
        echo "ok: $label -> $want"
    fi
    rm -rf "$home"
}

# macOS: Terminal runs bash as a login shell, which reads .bash_profile and
# never .bashrc.
expect "macOS bash, no start-up file" Darwin bash "" .bash_profile
expect "macOS bash, .bashrc exists" Darwin bash .bashrc .bash_profile
expect "macOS bash, .bash_profile exists" Darwin bash .bash_profile .bash_profile
expect "macOS bash, only .bash_login" Darwin bash .bash_login .bash_login
expect "macOS bash, only .profile" Darwin bash .profile .profile

# Linux: an interactive bash reads .bashrc.
expect "Linux bash, .bashrc exists" Linux bash .bashrc .bashrc
expect "Linux bash, no .bashrc" Linux bash "" .profile

# zsh reads .zshrc on both platforms.
expect "macOS zsh" Darwin zsh "" .zshrc
expect "Linux zsh" Linux zsh "" .zshrc

# Removing takes the block out and leaves the file behind.
home=$(mktemp -d)
SHELL=/bin/bash LOCAFY_PLATFORM=Darwin HOME="$home" sh "$script" > /dev/null
SHELL=/bin/bash LOCAFY_PLATFORM=Darwin HOME="$home" sh "$script" --remove > /dev/null
if grep -q "locafy-cli path >>>" "$home/.bash_profile"; then
    fail "remove: the block is still there"
else
    echo "ok: remove -> empty .bash_profile"
fi
rm -rf "$home"

if [ "$failures" -ne 0 ]; then
    echo "$failures check(s) failed" >&2
    exit 1
fi
echo "all checks passed"
