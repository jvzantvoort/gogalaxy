if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || :
fi
if [ "$1" -eq 1 ]; then
	systemctl --no-reload preset gogalaxy.service >/dev/null 2>&1 || :
	cat <<-EOF
		Create the first administrator and start the gogalaxy service:
		  cd / && sudo -u gogalaxy gogalaxy setup
		  sudo systemctl enable --now gogalaxy
	EOF
fi
# Files of packaging/systemd/install.sh take precedence over the package.
for f in /etc/systemd/system/gogalaxy.service /usr/local/bin/gogalaxy; do
	if [ -e "$f" ]; then
		echo "warning: $f of an earlier installation is used instead of this package; remove it, then run: systemctl daemon-reload && systemctl restart gogalaxy"
	fi
done
exit 0
