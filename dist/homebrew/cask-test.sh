#!/bin/bash
# Regression test for the Linux half of the cask dist/homebrew/update-cask.sh
# prints. Homebrew runs in a homebrew/brew container, with the Landlock sandbox
# it uses on users' machines, against stub releases built from
# deploy/rune-linux/rune.desktop and served from file:// URLs. The test checks
# the desktop menu entry across install, Rune's in-app upgrade, brew upgrade and
# brew uninstall, and that an entry the user wrote is left alone.
#
# Needs Docker on a Linux kernel with Landlock. IMAGE overrides the homebrew/brew
# image and ARCH (amd64 or arm64) the Docker server's architecture.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
image="${IMAGE:-ghcr.io/homebrew/brew:latest}"
work="$(mktemp -d "${TMPDIR:-/tmp}/cask-test-XXXXXX")"
trap 'rm -rf "$work"' EXIT

arch="${ARCH:-$(docker version --format '{{.Server.Arch}}')}"
case "$arch" in
amd64 | arm64) ;;
*)
	echo "unsupported Docker architecture: $arch" >&2
	exit 1
	;;
esac

ctx="$work/ctx"
mkdir -p "$work/fakebin" "$work/manifests" "$ctx/releases" "$ctx/casks"
cat >"$work/fakebin/curl" <<'EOF'
#!/bin/bash
for url; do :; done
cat "$MANIFEST_DIR/$(basename "$url")"
EOF
chmod +x "$work/fakebin/curl"

for version in 1.0.0 1.0.1; do
	app="$work/stub-$version/rune.app"
	mkdir -p "$app/bin" "$app/share/applications"
	printf '#!/bin/sh\necho %s\n' "$version" >"$app/bin/rune"
	chmod +x "$app/bin/rune"
	cp "$repo_root/deploy/rune-linux/rune.desktop" "$app/share/applications/"
	for size in 512x512 1024x1024; do
		mkdir -p "$app/share/icons/hicolor/$size/apps"
		printf 'icon\n' >"$app/share/icons/hicolor/$size/apps/rune.png"
	done
	tarball="$ctx/releases/rune-v$version-linux-$arch.tar.gz"
	COPYFILE_DISABLE=1 tar --format=ustar --no-xattrs -C "$work/stub-$version" -czf "$tarball" rune.app
	sha=$(shasum -a 256 "$tarball" | cut -d' ' -f1)
	for platform in darwin-arm64 darwin-amd64 linux-arm64 linux-amd64; do
		printf '{"version": "v%s", "sha256": "%s"}\n' "$version" "$sha" \
			>"$work/manifests/manifest-$platform.json"
	done
	PATH="$work/fakebin:$PATH" MANIFEST_DIR="$work/manifests" RELEASE_TAG="v$version" \
		"$repo_root/dist/homebrew/update-cask.sh" |
		sed 's|https://github.com/unstablebuild/rune/releases/download/v#{version}/rune-|file:///tmp/cask-test/releases/rune-|' \
			>"$ctx/casks/rune-$version.rb"
	grep -qF 'url "file:///tmp/cask-test/releases/rune-' "$ctx/casks/rune-$version.rb"
done

cat >"$ctx/run.sh" <<'EOF'
set -euo pipefail
export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_ANALYTICS=1 HOMEBREW_NO_ENV_HINTS=1
ctx=/tmp/cask-test
arch=$1
brew tap-new --no-git local/test >/dev/null
# tap-new turns developer mode on, which users don't have.
brew developer off >/dev/null
casks="$(brew --repository local/test)/Casks"
mkdir -p "$casks"
caskroom="$(brew --caskroom)/rune"
prefix="$(brew --prefix)"
entry="$HOME/.local/share/applications/rune.desktop"

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

brew_cask() {
	brew "$@" 2>&1 | tee "$ctx/brew.log"
	if grep -q 'Sandbox unavailable' "$ctx/brew.log"; then
		fail "Homebrew ran the cask steps without its sandbox, which this test must cover"
	fi
}

use_cask() { cp "$ctx/casks/rune-$1.rb" "$casks/rune.rb"; }

expect_linked() {
	[ -L "$entry" ] || fail "$entry is not a link"
	local want="$caskroom/$1/rune.desktop"
	[ "$(readlink "$entry")" = "$want" ] || fail "$entry links to $(readlink "$entry"), want $want"
	grep -qx "Exec=$prefix/bin/rune %F" "$entry" || fail "$entry has no absolute Exec="
	local icon
	icon=$(sed -n 's/^Icon=//p' "$entry")
	[ -f "$icon" ] || fail "Icon=$icon in $entry is not a file"
}

# A fresh home has no ~/.local/share for the entry's directory.
rm -rf "$HOME/.local"
use_cask 1.0.0
brew_cask install --cask local/test/rune
expect_linked 1.0.0

# Rune's in-app upgrade swaps rune.app inside the Caskroom version directory.
app="$caskroom/1.0.0/rune.app"
mkdir "$app.new"
tar -xzf "$ctx/releases/rune-v1.0.1-linux-$arch.tar.gz" -C "$app.new"
mv "$app" "$app.bak-1.0.0"
mv "$app.new/rune.app" "$app"
rm -rf "$app.new" "$app.bak-1.0.0"
expect_linked 1.0.0
[ "$("$prefix/bin/rune")" = 1.0.1 ] || fail "the in-app upgrade did not reach $prefix/bin/rune"

use_cask 1.0.1
brew_cask upgrade --cask --greedy local/test/rune
expect_linked 1.0.1
[ ! -e "$caskroom/1.0.0" ] || fail "brew upgrade left $caskroom/1.0.0"

brew_cask uninstall --cask local/test/rune
[ ! -e "$entry" ] && [ ! -L "$entry" ] || fail "brew uninstall left $entry"

# An entry the user wrote, e.g. with install.sh, is neither replaced nor removed.
mkdir -p "$(dirname "$entry")"
printf '[Desktop Entry]\nName=Mine\n' >"$entry"
brew_cask install --cask local/test/rune
[ ! -L "$entry" ] && grep -qx 'Name=Mine' "$entry" || fail "brew install replaced $entry"
brew_cask uninstall --cask local/test/rune
[ ! -L "$entry" ] && grep -qx 'Name=Mine' "$entry" || fail "brew uninstall changed $entry"

echo 'PASS: Homebrew cask desktop entry'
EOF

COPYFILE_DISABLE=1 tar --no-xattrs -C "$ctx" -cf - . |
	docker run --rm -i --platform "linux/$arch" "$image" bash -c \
		'mkdir -p /tmp/cask-test && tar -xf - -C /tmp/cask-test && bash /tmp/cask-test/run.sh "$0"' \
		"$arch"
