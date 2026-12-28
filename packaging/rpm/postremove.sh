if [ -d /run/systemd/system ]; then
	systemctl daemon-reload || :
	if [ "$1" -ge 1 ]; then # an upgrade
		systemctl try-restart gogalaxy.service || :
	fi
fi
