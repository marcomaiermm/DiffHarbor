#!/bin/sh
# Installs the diffharbor CLI, one static binary, without sudo:
#   curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
# DIFFHARBOR_INSTALL_DIR picks the dir (default ~/.local/bin), DIFFHARBOR_DOWNLOAD a mirror of the release's assets.
set -eu

dir=${DIFFHARBOR_INSTALL_DIR:-$HOME/.local/bin}
url=${DIFFHARBOR_DOWNLOAD:-https://github.com/marcomaiermm/DiffHarbor/releases/latest/download}

fail() {
	echo "diffharbor: $*" >&2
	exit 1
}

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "no build for $(uname -s); on Windows, install it in WSL" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "no build for $(uname -m)" ;;
esac
asset=diffharbor-$os-$arch

if command -v curl >/dev/null 2>&1; then
	get() { curl -fsSL --retry 2 -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	get() { wget -q -O "$2" "$1"; }
else
	fail "needs curl or wget"
fi
if command -v sha256sum >/dev/null 2>&1; then
	sha() { sha256sum "$1" | cut -d' ' -f1; }
else
	sha() { shasum -a 256 "$1" | cut -d' ' -f1; } # macOS
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
get "$url/checksums.txt" "$tmp/checksums.txt"
get "$url/$asset" "$tmp/$asset"
want=$(awk -v a="$asset" '$2 == a || $2 == "*" a { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] && [ "$want" = "$(sha "$tmp/$asset")" ] || fail "checksum mismatch for $asset, nothing installed"
chmod 755 "$tmp/$asset"
version=$("$tmp/$asset" version) || fail "$asset doesn't run here"

mkdir -p "$dir"
cp "$tmp/$asset" "$dir/.diffharbor.new"
mv -f "$dir/.diffharbor.new" "$dir/diffharbor" # a rename: a running diffharbor keeps its file
echo "installed diffharbor $version in $dir"
next=diffharbor
case :$PATH: in
*:"$dir":*) ;;
*)
	next=$dir/diffharbor
	shell=${SHELL:-}
	if [ "${shell##*/}" = fish ]; then
		echo "add it to your PATH: fish_add_path $dir"
	else
		echo "add it to your PATH: put export PATH=\"$dir:\$PATH\" in your shell's rc file"
	fi
	;;
esac
if [ -t 1 ]; then # init asks questions: not for a script or an agent
	echo "next: $next init"
fi
