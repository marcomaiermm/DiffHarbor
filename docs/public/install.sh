#!/bin/sh
# Installs the diffharbor CLI, one static binary, without sudo:
#   curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh
# or a server for your team with Docker Compose, in ./diffharbor and without the CLI:
#   curl -fsSL https://marcomaiermm.github.io/DiffHarbor/install.sh | sh -s -- --server
# It takes the model keys set in the environment, else it asks for one.
# DIFFHARBOR_INSTALL_DIR picks the dir (default ~/.local/bin), DIFFHARBOR_DOWNLOAD a mirror of the release's assets.
set -eu

url=${DIFFHARBOR_DOWNLOAD:-https://github.com/marcomaiermm/DiffHarbor/releases/latest/download}

fail() {
	echo "diffharbor: $*" >&2
	exit 1
}

server=
case $#:${1:-} in
0:) ;;
1:--server) server=1 ;;
*) fail "unknown arguments: $*; there is only --server" ;;
esac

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

# ask_key asks for a provider and its key, on the terminal: stdin is this script when it is piped to sh.
ask_key() {
	(: </dev/tty) 2>/dev/null || fail "no terminal to ask for a model key: set OPENAI_API_KEY, ANTHROPIC_API_KEY or DEEPSEEK_API_KEY"
	printf 'Which model provider reviews? Your code goes there.\n  1) OpenAI  2) Anthropic  3) DeepSeek\n> ' >/dev/tty
	read -r n </dev/tty || fail "no answer, nothing set up"
	case $n in
	1) name=OPENAI_API_KEY ;;
	2) name=ANTHROPIC_API_KEY ;;
	3) name=DEEPSEEK_API_KEY ;;
	*) fail "want 1, 2 or 3, nothing set up" ;;
	esac
	printf '%s (hidden): ' "$name" >/dev/tty
	tty=$(stty -g </dev/tty)
	trap 'stty "$tty" </dev/tty; echo >/dev/tty; exit 130' INT TERM HUP
	stty -echo </dev/tty
	read -r key </dev/tty || key=
	stty "$tty" </dev/tty
	trap - INT TERM HUP
	echo >/dev/tty
	add_key "$name" "$key"
}

# add_key writes a provider's key to .env, and the URL of its gateway when one is set: without it, a later start would
# send the code to the provider itself.
add_key() {
	add_env "$1" "$2"
	base=${1%_API_KEY}_BASE_URL
	eval "gateway=\${$base:-}"
	[ -z "$gateway" ] || add_env "$base" "$gateway"
}

# add_env writes to .env in single quotes: Compose takes what is in them as it is, except a quote or a backslash.
add_env() {
	case $2 in
	'' | *[[:space:]\'\\]*) fail "$1 is empty or has a space, a quote or a backslash, nothing set up" ;;
	esac
	printf "%s='%s'\n" "$1" "$2" >>"$tmp/.env"
}

setup_server() {
	dir=$PWD/diffharbor
	[ ! -e "$dir" ] || fail "$dir is there already, nothing changed"
	[ "$arch" = amd64 ] || fail "the server's image is for x86-64 only"
	docker compose version >/dev/null 2>&1 || fail "the server needs Docker with Compose: https://docs.docker.com/engine/install/"
	runtimes=$(docker info --format '{{json .Runtimes}}') || fail "Docker doesn't answer: is it running, and may you use it?"
	get https://raw.githubusercontent.com/marcomaiermm/DiffHarbor/main/compose.example.yml "$tmp/compose.yml"

	(umask 077 && : >"$tmp/.env")
	for name in OPENAI_API_KEY ANTHROPIC_API_KEY DEEPSEEK_API_KEY; do
		eval "key=\${$name:-}"
		[ -n "$key" ] || continue
		add_key "$name" "$key"
		echo "using $name from your environment"
	done
	[ -s "$tmp/.env" ] || ask_key

	mkdir "$dir"
	# Only this machine reaches the port: the proxy brings HTTPS.
	sed 's/"3000:3000"/"127.0.0.1:3000:3000"/' "$tmp/compose.yml" >"$dir/compose.yml"
	cp -p "$tmp/.env" "$dir/.env" # -p: only you can read it
	case $runtimes in
	*sysbox-runc*) ;;
	*)
		cat >"$dir/compose.override.yml" <<-'EOF'
			# Sysbox was missing, so tests that start containers can't run. With Sysbox installed, delete this file.
			services:
			  diffharbor:
			    environment:
			      DOCKER_HOST: ""
			  dind:
			    profiles: [sysbox]
		EOF
		echo "no Sysbox here: tests that start containers can't run, see $dir/compose.override.yml"
		;;
	esac
	echo "created $dir, starting the server"
	cd "$dir"
	docker compose up -d || fail "the server didn't start. Fix it, then in $dir: docker compose up -d"

	link= i=0
	while [ -z "$link" ] && [ $i -lt 30 ]; do
		link=$(docker compose logs diffharbor 2>/dev/null | sed -n 's|.*\(/install/github?token=[A-Za-z0-9]*\).*|\1|p' | tail -n 1)
		[ -n "$link" ] || sleep 1
		i=$((i + 1))
	done
	[ -n "$link" ] || fail "no setup link after 30 s. Look for the reason in $dir: docker compose logs diffharbor"
	cat <<-EOF

		The server runs on 127.0.0.1:3000. Next:
		1. Put a proxy with HTTPS in front: https://marcomaiermm.github.io/DiffHarbor/quick-start/#making-it-reachable
		2. Create the GitHub App, on your domain: https://<host>$link
		   After a restart the link is a new one, in $dir: docker compose logs diffharbor | grep install/github
		   GitLab or Forgejo: https://marcomaiermm.github.io/DiffHarbor/quick-start/#connecting-your-forge
	EOF
}

if [ -n "$server" ]; then
	setup_server
	exit
fi

dir=${DIFFHARBOR_INSTALL_DIR:-$HOME/.local/bin}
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
