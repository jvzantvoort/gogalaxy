# The configuration and data belong to this user, so it has to exist before
# the files are installed. Same line as in packaging/systemd/gogalaxy.sysusers.
if ! getent passwd gogalaxy >/dev/null; then
	systemd-sysusers --replace=/usr/lib/sysusers.d/gogalaxy.conf - <<-EOF
		u gogalaxy - "gogalaxy server" /var/lib/gogalaxy /usr/sbin/nologin
	EOF
fi
