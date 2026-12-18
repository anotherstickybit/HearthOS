#!/usr/bin/env bash
set -euo pipefail

if (( EUID != 0 )); then
    echo "Run this installer with sudo or as root." >&2
    exit 1
fi

for command_name in docker getent groupadd sha256sum systemctl useradd usermod; do
    if ! command -v "$command_name" >/dev/null 2>&1; then
        echo "Required command is missing: $command_name" >&2
        exit 1
    fi
done
if ! getent group docker >/dev/null; then
    echo "The docker group is required. Install Docker before HearthOS." >&2
    exit 1
fi

release_dir=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
cd "$release_dir"
sha256sum --check SHA256SUMS

if ! getent group hearthos >/dev/null; then
    groupadd --system hearthos
fi
if ! id hearthos >/dev/null 2>&1; then
    useradd --system --gid hearthos --home-dir /var/lib/hearthos --shell "$(command -v nologin)" hearthos
fi
usermod --append --groups docker hearthos

install -d -o root -g hearthos -m 0750 /etc/hearthos
install -d -o hearthos -g hearthos -m 0750 /var/lib/hearthos /var/lib/hearthos/media
if [[ ! -e /etc/hearthos/config.yaml ]]; then
    install -o root -g hearthos -m 0640 config.pi.yaml /etc/hearthos/config.yaml
fi
install -o root -g root -m 0755 hearthos /usr/local/bin/hearthos
install -o root -g root -m 0644 hearthos.service /etc/systemd/system/hearthos.service

systemctl daemon-reload
systemctl enable hearthos.service
systemctl restart hearthos.service
systemctl is-active --quiet hearthos.service

echo "HearthOS is active and listening on 0.0.0.0:8080 (all interfaces). Complete the setup wizard from a device on the LAN at http://PI_HOST:8080."
