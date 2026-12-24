# Shared by gen-openh264.sh and gen-libde265.sh [-check] GOASM [TARBALL].
check=0
if [ "${1:-}" = -check ]; then check=1; shift; fi
goasm=$(cd "${1:?expected GOASM [TARBALL]}" && pwd)
tree=46d1d02d07aae4ef9aa81b06714d50d3af5935dd
[ "$(git -C "$goasm" rev-parse 'HEAD^{tree}')" = "$tree" ] || { echo "expected goasm tree $tree" >&2; exit 1; }
root=$(cd "$(dirname "$0")/.." && pwd)
dest=$root/video/internal/soft/$name
for f in "$root"/video/internal/soft/goasm/host/*.go; do cmp "$f" "$goasm/host/$(basename "$f")"; done
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tarball=${2:-}
if [ -z "$tarball" ]; then
 tarball=$tmp/src.tgz
 curl -fsSL --retry 3 -o "$tarball" "$url"
fi
echo "$sha  $tarball" | sha256sum -c --quiet
mkdir "$tmp/src" "$tmp/out"
tar xzf "$tarball" -C "$tmp/src" --strip-components=1
ln -s "$dest/csrc" "$tmp/csrc"
cd "$tmp"
export CGO_ENABLED=0
llvm=$("$goasm/scripts/llvm-bin.sh")
libc=$goasm/libc
"$goasm/scripts/pass.sh" "$tmp/shadow.so" >/dev/null
go -C "$goasm" build -o "$tmp/goasm" ./cmd/goasm
publish() {
 if [ "$check" = 1 ]; then
  cmp "src/$license" "$dest/$license"
  diff -qr out "$dest/$pkg" -x host.go -x decoder.go
 else
  mkdir -p "$dest/$pkg"
  cp "src/$license" "$dest/"
  cp out/* "$dest/$pkg/"
 fi
}
