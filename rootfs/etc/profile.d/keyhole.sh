PS1='\h:\w# '
alias ll='ls -lh'
if [ -z "$KEYHOLE_GREETED" ] && [ -t 1 ]; then
	export KEYHOLE_GREETED=1
	echo "You are root. Your files are in /data/files."
	echo "Anything saved outside /data is gone after a restart."
	echo
fi
