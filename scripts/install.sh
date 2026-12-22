#!/bin/sh
# Jules.Solutions Installer: the download script for macOS and Linux.
# Usage: curl -fsSL https://auth.jules.solutions/install | sh
#
# It takes the installer of the latest release for this computer, checks it against the release's checksums.txt, and
# starts it. When it cannot check, or the check fails, nothing is started. The download is removed at the end.
# auth.jules.solutions serves this file from the main branch: a change is live within minutes of its merge.

set -eu

BASE="https://github.com/Jules-Solutions/jules-installer/releases/latest/download"

fail() {
    echo "Error: $*" >&2
    echo "Nothing was started. Please try again in a few minutes." >&2
    exit 1
}

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | cut -d ' ' -f 1
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | cut -d ' ' -f 1
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 -r "$1" | cut -d ' ' -f 1
    fi
}

# In a function, called on the last line: a script that was cut off on its way does nothing.
main() {
    echo "Jules.Solutions Installer"
    command -v curl >/dev/null 2>&1 || fail "curl is not installed."

    os=$(uname -s | tr '[:upper:]' '[:lower:]')
    arch=$(uname -m)
    case "$arch" in
        x86_64 | amd64) arch=amd64 ;;
        aarch64 | arm64) arch=arm64 ;;
    esac

    dir=$(mktemp -d)
    trap 'rm -rf "$dir"' EXIT
    trap 'exit 130' INT TERM

    curl -fsSL "$BASE/checksums.txt" -o "$dir/checksums.txt" || fail "The list of the latest release could not be downloaded."
    # Its lines are "<sha256>  <file>".
    line=$(grep -E "^[0-9a-f]{64}  jules-setup_[0-9A-Za-z.-]+_${os}_${arch}\.tar\.gz\$" "$dir/checksums.txt" | head -n 1) || true
    [ -n "$line" ] || fail "There is no installer for $os/$arch in the latest release."
    want=${line%% *}
    file=${line##* }
    echo "Downloading $file ..."
    curl -fsSL "$BASE/$file" -o "$dir/$file" || fail "$file could not be downloaded."

    got=$(sha256 "$dir/$file")
    [ -n "$got" ] || fail "This computer has no sha256sum, shasum or openssl, so the download cannot be checked."
    [ "$got" = "$want" ] || fail "The download does not match its checksum."

    tar -xzf "$dir/$file" -C "$dir" jules-setup || fail "$file holds no jules-setup."
    chmod +x "$dir/jules-setup"
    echo ""

    code=0
    "$dir/jules-setup" "$@" || code=$?
    return "$code"
}

main "$@"
