#!/usr/bin/env bash
set -euo pipefail

if (( $# != 2 )); then
    echo "Usage: $0 RELEASE_ARCHIVE PI_USER@PI_HOST" >&2
    exit 2
fi

archive=$1
target=$2
archive_name=$(basename -- "$archive")
release_name=${archive_name%.tar.gz}
if [[ "$release_name" == "$archive_name" || "$archive_name" == *$'\n'* ]]; then
    echo "Release archive must have a .tar.gz suffix." >&2
    exit 2
fi
if [[ ! -f "$archive" || ! -f "$archive.sha256" ]]; then
    echo "Release archive or its checksum is missing." >&2
    exit 1
fi

archive_dir=$(CDPATH= cd -- "$(dirname -- "$archive")" && pwd)
if command -v sha256sum >/dev/null 2>&1; then
    (cd "$archive_dir" && sha256sum --check "$archive_name.sha256")
elif command -v shasum >/dev/null 2>&1; then
    (cd "$archive_dir" && shasum -a 256 --check "$archive_name.sha256")
else
    echo "sha256sum or shasum is required to verify the release." >&2
    exit 1
fi

remote_dir=$(ssh -- "$target" 'mktemp -d "${TMPDIR:-/tmp}/hearthos-release.XXXXXX"')
if [[ -z "$remote_dir" || "$remote_dir" == *$'\n'* ]]; then
    echo "Could not allocate a remote temporary directory." >&2
    exit 1
fi
cleanup() {
    ssh -- "$target" "rm -rf -- '$remote_dir'" >/dev/null 2>&1 || true
}
trap cleanup EXIT HUP INT TERM

scp -- "$archive" "$target:$remote_dir/"
# -t forces a pseudo-terminal so the remote "sudo install.sh" can prompt for
# the password; without a tty sudo aborts with "a terminal is required".
ssh -t -- "$target" "tar -xzf '$remote_dir/$archive_name' -C '$remote_dir' && sudo '$remote_dir/$release_name/install.sh'"
