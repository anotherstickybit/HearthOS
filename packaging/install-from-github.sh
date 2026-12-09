#!/usr/bin/env bash
set -euo pipefail

repository="${HEARTHOS_GITHUB_REPOSITORY:-anotherstickybit/HearthOs}"
version="${1:-latest}"

if [[ ! "$repository" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]]; then
    echo "HEARTHOS_GITHUB_REPOSITORY must have the form owner/repository." >&2
    exit 2
fi
if [[ "$version" != "latest" && ! "$version" =~ ^v[0-9A-Za-z._-]+$ ]]; then
    echo "Usage: $0 [latest|vX.Y.Z]" >&2
    exit 2
fi

case "$(uname -m)" in
    aarch64 | arm64) ;;
    *)
        echo "This release requires a 64-bit ARM Raspberry Pi (aarch64)." >&2
        exit 1
        ;;
esac

for command_name in curl mktemp sha256sum tar; do
    if ! command -v "$command_name" >/dev/null 2>&1; then
        echo "Required command is missing: $command_name" >&2
        exit 1
    fi
done
if (( EUID != 0 )) && ! command -v sudo >/dev/null 2>&1; then
    echo "sudo is required when this installer is not run as root." >&2
    exit 1
fi

curl_args=(--fail --location --silent --show-error --proto '=https' --tlsv1.2)
if [[ "$version" == "latest" ]]; then
    if ! release_url=$(curl "${curl_args[@]}" --output /dev/null --write-out '%{url_effective}' \
        "https://github.com/${repository}/releases/latest"); then
        echo "Could not find a published stable release for ${repository}." >&2
        exit 1
    fi
    version="${release_url##*/}"
    if [[ ! "$version" =~ ^v[0-9A-Za-z._-]+$ ]]; then
        echo "Could not determine the latest stable release tag." >&2
        exit 1
    fi
fi

archive_version="${version#v}"
archive="hearthos-${archive_version}-linux-arm64.tar.gz"
release_dir="hearthos-${archive_version}-linux-arm64"
download_url="https://github.com/${repository}/releases/download/${version}"
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/hearthos-release.XXXXXX")
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

echo "Downloading HearthOS ${version} for Linux/ARM64..."
curl "${curl_args[@]}" --output "${work_dir}/${archive}" "${download_url}/${archive}"
curl "${curl_args[@]}" --output "${work_dir}/${archive}.sha256" "${download_url}/${archive}.sha256"
(cd "$work_dir" && sha256sum --check "${archive}.sha256")
tar -xzf "${work_dir}/${archive}" -C "$work_dir"

if (( EUID == 0 )); then
    "${work_dir}/${release_dir}/install.sh"
else
    sudo "${work_dir}/${release_dir}/install.sh"
fi

echo "Installed HearthOS ${version}. Re-run this command with a newer tag to update."
