#!/bin/sh
set -eu

repo_url=https://github.com/xAmarnath/ApexClaw.git

case $(uname -s) in
    Linux|Darwin) ;;
    *) echo "This installer supports Linux and macOS. See the README for source build instructions." >&2; exit 1 ;;
esac

for tool in git go; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "ApexClaw requires Git, Go 1.25 or later, and a C compiler." >&2
        exit 1
    fi
done

bin_dir=/usr/local/bin
if [ ! -w "$bin_dir" ]; then
    bin_dir="$HOME/.local/bin"
    mkdir -p "$bin_dir"
fi

build_dir=$(mktemp -d "${TMPDIR:-/tmp}/apexclaw.XXXXXXXX")
trap 'rm -rf -- "$build_dir"' EXIT
trap 'exit 1' HUP INT TERM

echo "Building ApexClaw from $repo_url"
git clone --depth 1 --no-tags -- "$repo_url" "$build_dir/src"
(
    cd "$build_dir/src"
    CGO_ENABLED=1 go build -mod=readonly -trimpath -o "$build_dir/apexclaw" .
)
install -m 0755 "$build_dir/apexclaw" "$bin_dir/apexclaw"
echo "Installed $bin_dir/apexclaw"

case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) echo "Add $bin_dir to PATH to run apexclaw by name." ;;
esac

echo "Run $bin_dir/apexclaw from the directory where you want to keep your configuration."
