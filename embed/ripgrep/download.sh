#!/bin/bash
# Download script for ripgrep binaries
# Run from project root: ./embed/ripgrep/download.sh
#
# This downloads the official ripgrep binaries from GitHub releases and
# places them with the exact filenames expected by embed.go so that
# `//go:embed` can pick them up at build time.
#
# MIT licensed - ripgrep is © BurntSushi

set -e

VERSION="15.1.0"
DEST_DIR="$(dirname "$0")"

# Map a Go (os, arch) pair to:
#   - the ripgrep release asset name fragment (uses kernel arch convention)
#   - the ripgrep target triple suffix used in the GitHub release asset name
#   - the embedded filename expected by embed.go (uses Go convention)
# embed.go expects:  rg-windows-amd64.exe, rg-linux-amd64, rg-linux-arm64,
#                    rg-darwin-amd64, rg-darwin-arm64
#
# Note on Linux variants: ripgrep 15.1.0 ships:
#   - x86_64   -> x86_64-unknown-linux-musl
#   - aarch64  -> aarch64-unknown-linux-gnu  (no musl build for arm64)
# So we pass the target-triple suffix per (os, arch) pair.

# extract_zip unpacks a .zip into dest and fails when no extractor produced the
# file the caller needs. unzip is not in the GitHub windows-latest image and
# the tar that Git Bash puts on PATH is GNU tar, which cannot read zip, so
# Expand-Archive is the extractor that actually exists on a Windows runner.
extract_zip() {
    local archive="$1" dest="$2" want="$3"
    mkdir -p "$dest"

    if command -v unzip >/dev/null 2>&1 && unzip -o -q "$archive" -d "$dest" 2>/dev/null && zip_holds "$dest" "$want"; then
        return 0
    fi

    local ps=""
    if command -v pwsh >/dev/null 2>&1; then
        ps=pwsh
    elif command -v powershell >/dev/null 2>&1; then
        ps=powershell
    fi
    if [ -n "$ps" ] && RG_ZIP="$archive" RG_DEST="$dest" "$ps" -NoProfile -NonInteractive -Command 'Expand-Archive -LiteralPath $env:RG_ZIP -DestinationPath $env:RG_DEST -Force' >/dev/null 2>&1 && zip_holds "$dest" "$want"; then
        return 0
    fi

    if tar -xf "$archive" -C "$dest" 2>/dev/null && zip_holds "$dest" "$want"; then
        return 0
    fi

    echo "ERROR: could not extract ${archive} (tried unzip, Expand-Archive and tar)" >&2
    return 1
}

# zip_holds reports whether dest already contains the file the caller needs, so
# a partial extraction cannot pass for a successful one.
zip_holds() {
    [ -n "$(find "$1" -type f -name "$2" 2>/dev/null | head -n 1)" ]
}

download_one() {
    local goos="$1"            # windows | linux | darwin
    local goarch="$2"          # amd64 | arm64
    local rg_arch="$3"         # x86_64 | aarch64
    local target_suffix="$4"   # e.g. x86_64-unknown-linux-musl
    local rg_ext="$5"          # zip | tar.gz
    local out_name="$6"        # e.g. rg-linux-amd64

    local base="ripgrep-${VERSION}-${target_suffix}"
    local url="https://github.com/BurntSushi/ripgrep/releases/download/${VERSION}/${base}.${rg_ext}"
    local tmp="${DEST_DIR}/.rg-${goos}-${goarch}.${rg_ext}"

    echo ">>> ${goos}/${goarch} ← ${url}"
    for i in 1 2 3; do
        if curl -L --fail --progress-bar -o "$tmp" "$url"; then
            break
        fi
        echo "    retry $i..."
        sleep 2
    done

    case "$rg_ext" in
        zip)
            # Windows zip layout: ripgrep-VER-x86_64-pc-windows-msvc/rg.exe
            local extract_dir="${DEST_DIR}/.rg-extract-${goos}-${goarch}"
            rm -rf "$extract_dir"
            extract_zip "$tmp" "$extract_dir" "rg.exe" || exit 1
            find "$extract_dir" -type f -name "rg.exe" -exec mv -f {} "${DEST_DIR}/${out_name}" \;
            rm -rf "$extract_dir" "$tmp"
            if [ ! -f "${DEST_DIR}/${out_name}" ]; then
                echo "ERROR: ${out_name} was not produced from ${base}.${rg_ext}" >&2
                exit 1
            fi
            ;;
        tar.gz)
            # Linux/Darwin tarball layout: ripgrep-VER-.../rg
            tar -xzf "$tmp" -C "$DEST_DIR"
            local found
            found="$(find "$DEST_DIR" -maxdepth 3 -type f -name "rg" -path "*/${base}/*" | head -n 1 || true)"
            if [ -z "$found" ]; then
                echo "ERROR: could not find 'rg' inside ${base}" >&2
                exit 1
            fi
            mv -f "$found" "${DEST_DIR}/${out_name}"
            chmod 0755 "${DEST_DIR}/${out_name}"
            rm -f "$tmp"
            # Clean up the extracted directory tree
            find "$DEST_DIR" -maxdepth 1 -type d -name "${base}" -exec rm -rf {} +
            ;;
    esac
}

# Create destination directory
mkdir -p "$DEST_DIR"

# Download every supported platform (CI builds all, so it needs them all).
# Comment out any platform you don't need locally to save bandwidth.
download_one windows amd64 x86_64 x86_64-pc-windows-msvc      zip      "rg-windows-amd64.exe"
download_one linux   amd64 x86_64 x86_64-unknown-linux-musl   tar.gz   "rg-linux-amd64"
download_one linux   arm64 aarch64 aarch64-unknown-linux-gnu  tar.gz   "rg-linux-arm64"
download_one darwin  amd64 x86_64 x86_64-apple-darwin         tar.gz   "rg-darwin-amd64"
download_one darwin  arm64 aarch64 aarch64-apple-darwin       tar.gz   "rg-darwin-arm64"

# Metadata
echo "VERSION=$VERSION" > "${DEST_DIR}/.version"
echo "DOWNLOAD_DATE=$(date -Iseconds)" >> "${DEST_DIR}/.version"

echo
echo "Done. Embedded ripgrep binaries in ${DEST_DIR}:"
ls -la "$DEST_DIR"