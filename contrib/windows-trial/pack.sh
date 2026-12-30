#!/usr/bin/env bash
# pack.sh: puts the trial's folder together. See README.md.
#
#     bash contrib/windows-trial/pack.sh <yardr.exe> <new directory>
#
# It fetches herdr and its licence at the version pinned here, and takes
# neither with another sum.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
yardr=$1
out=$2/yardr-trial
release=https://github.com/herdrdev/herdr/releases/download/v0.9.5/herdr-windows-x86_64.zip
licence=https://raw.githubusercontent.com/herdrdev/herdr/v0.9.5/LICENSE
mkdir -p "$out/licenses/herdr"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# fetch <url> <sha256> <file>
fetch() {
  curl -fsSL --retry 3 -o "$3" "$1"
  echo "$2 *$3" | sha256sum -c - >&2
}
fetch "$release" d2c6c9c971c43a0bfdde8c692a9a1a7a45c3e4807cd01ae45662b4734fac1cbf "$work/herdr.zip"
fetch "$licence" c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4 "$out/licenses/herdr/LICENSE"
cp -R "$here/zip/." "$out/"
# Windows' own tar reads a zip; Git for Windows has no unzip, and a tar that
# does not.
"$(cygpath -S)/tar.exe" -xf "$(cygpath -w "$work/herdr.zip")" -C "$(cygpath -w "$out/bin")"
mv "$out/bin/THIRD-PARTY-NOTICES" "$out/licenses/herdr/"
cp "$yardr" "$out/bin/yardr.exe"
mkdir "$out/licenses/yardr"
cp "$here/../../LICENSE" "$here/../../NOTICE" "$out/licenses/yardr/"
(cd "$out" && find . -type f | sort)
