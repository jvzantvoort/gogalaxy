if [ "$1" -eq 0 ]; then
	if [ -d /run/systemd/system ]; then
		systemctl stop gogalaxy.service || :
	fi
	systemctl --no-reload disable gogalaxy.service >/dev/null 2>&1 || :
fi
