#!/usr/bin/env bash
set -euo pipefail

if (( EUID != 0 )); then
    echo "Run this installer with sudo or as root." >&2
    exit 1
fi

for command_name in docker getent groupadd realpath runuser sha256sum systemctl useradd usermod; do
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

# Optional media library path. The service runs sandboxed (ProtectSystem=strict),
# so an external media mount is read-only unless it is added to ReadWritePaths.
# When a path is supplied we create a drop-in that (a) makes the mount writable
# inside the sandbox and (b) pre-fills the setup wizard's allowed roots.
media_path="${HEARTHOS_MEDIA_PATH:-}"
if [[ -z "$media_path" ]]; then
    # Read from the controlling terminal so the prompt still works when this
    # script is piped (e.g. `curl ... | bash`), where stdin is not a terminal.
    # The braces keep 2>/dev/null from silencing stderr for the whole script.
    if { exec 3</dev/tty; } 2>/dev/null; then
        read -rp "Media library path (absolute, e.g. /mnt/ssd1/MediaLibrary; leave blank to skip): " media_path <&3 || media_path=""
        exec 3<&-
    fi
fi
media_path="${media_path#"${media_path%%[![:space:]]*}"}"  # ltrim
media_path="${media_path%"${media_path##*[![:space:]]}"}"  # rtrim

if [[ -n "$media_path" ]]; then
    if [[ "$media_path" != /* ]]; then
        echo "Media library path must be absolute (got: ${media_path})." >&2
        exit 1
    fi
    # Resolve "..", "." and symlinks before checking for protected locations.
    media_path=$(realpath -m -- "$media_path")
    # These characters are special in systemd units or in the allowed-roots list.
    if [[ "$media_path" == *[[:space:],%\"\'\\]* ]]; then
        echo "Media library path must not contain spaces, commas, quotes, backslashes, or %." >&2
        exit 1
    fi
    case "$media_path" in
        / | /bin | /bin/* | /boot | /boot/* | /dev | /dev/* | /etc | /etc/* | /lib | /lib/* | \
            /proc | /proc/* | /run | /run/* | /sbin | /sbin/* | /sys | /sys/* | /usr | /usr/* | \
            /var | /var/lib | /var/lib/hearthos)
            echo "Refusing to use the system directory ${media_path} as a media library." >&2
            exit 1
            ;;
        /home | /home/* | /root | /root/* | /tmp | /tmp/* | /var/tmp | /var/tmp/*)
            echo "The HearthOS service sandbox cannot access ${media_path}; choose a path outside /home, /root, and temporary directories." >&2
            exit 1
            ;;
    esac

    # Only a directory created here gets its ownership set. An existing library
    # may be shared with Plex, qBittorrent, or Samba, so leave its access alone.
    if [[ ! -e "$media_path" ]]; then
        # Failure (e.g. a read-only mount) is reported by the access check below.
        install -d -o hearthos -g hearthos -m 0750 "$media_path" || true
    fi
    # shellcheck disable=SC2016 # $1 is expanded by the inner shell.
    if runuser -u hearthos -- sh -c 'test -d "$1" && test -r "$1" && test -w "$1" && test -x "$1"' sh "$media_path"; then
        install -d -m 0755 /etc/systemd/system/hearthos.service.d
        # A dedicated file leaves override.conf (systemctl edit) untouched.
        {
            printf '# Managed by the HearthOS installer; use "systemctl edit hearthos" for changes.\n'
            printf '[Service]\n'
            printf 'ReadWritePaths=%s\n' "$media_path"
            printf 'Environment=HEARTHOS_FILES_ALLOWED_ROOTS=%s,/var/lib/hearthos/media\n' "$media_path"
        } > /etc/systemd/system/hearthos.service.d/10-media-library.conf
        echo "Media library ${media_path} added to the service sandbox and setup wizard."
    else
        echo "WARNING: the hearthos user cannot read and write ${media_path}; it was not configured." >&2
        echo "  Its permissions were left unchanged. Grant access, then re-run this installer, e.g.:" >&2
        echo "    sudo setfacl -m u:hearthos:rwx ${media_path}" >&2
        echo "  For exFAT/NTFS drives, set access with the mount options instead." >&2
    fi
fi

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
