#!/bin/sh
# Install or upgrade gogalaxy as a systemd service (RHEL 10 / Rocky Linux 10).
# Works from a source checkout (after "make build") and from an unpacked
# release archive. An existing configuration file is never changed.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
top=$(cd "$here/../.." && pwd)
config=/etc/gogalaxy/gogalaxy.yaml

if [ "$(id -u)" -ne 0 ]; then
	echo "install.sh: must be run as root" >&2
	exit 1
fi
if [ -e /usr/lib/systemd/system/gogalaxy.service ]; then
	echo "install.sh: gogalaxy is installed as a package; upgrade that instead" >&2
	exit 1
fi
if [ ! -x "$top/gogalaxy" ]; then
	echo "install.sh: $top/gogalaxy not found; run 'make build' first" >&2
	exit 1
fi

install -D -m 0644 "$here/gogalaxy.sysusers" /etc/sysusers.d/gogalaxy.conf
systemd-sysusers /etc/sysusers.d/gogalaxy.conf

install -D -m 0755 "$top/gogalaxy" /usr/local/bin/gogalaxy
install -D -m 0644 "$here/gogalaxy.service" /etc/systemd/system/gogalaxy.service
install -d -m 0750 -o gogalaxy -g gogalaxy /var/lib/gogalaxy

# The configuration may hold server.secret_key, so it is not world readable.
install -d -m 0755 /etc/gogalaxy
if [ ! -e "$config" ]; then
	install -m 0640 -g gogalaxy "$top/gogalaxy.example.yaml" "$config"
fi

# Correct SELinux labels regardless of where the files came from.
if command -v restorecon >/dev/null 2>&1; then
	restorecon -R /usr/local/bin/gogalaxy /etc/gogalaxy /var/lib/gogalaxy \
		/etc/systemd/system/gogalaxy.service /etc/sysusers.d/gogalaxy.conf
fi

systemctl daemon-reload
systemctl try-restart gogalaxy.service

echo "Installed. Review $config, then create the first administrator and start the service:"
echo "  cd / && sudo -u gogalaxy /usr/local/bin/gogalaxy setup"
echo "  sudo systemctl enable --now gogalaxy"
