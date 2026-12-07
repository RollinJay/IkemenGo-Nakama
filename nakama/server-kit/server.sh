#!/bin/sh
# Runs Nakama Matchmaker's server program with this folder's configuration
# (config/), for example:
#   ./server.sh list             the servers (add-server.sh adds them)
#   ./server.sh show mygame      what players enter
#   ./server.sh run mygame       run one in this terminal
# Each server's <id>-server service runs "run <id>" through it.
HERE=$(CDPATH= cd -- "$(dirname -- "$(readlink -f -- "$0")")" && pwd)
. "$HERE/settings.sh"

if [ -z "$MATCHMAKER" ]; then
	for program in "$HERE/programs/matchmaker/bin/nakama-matchmaker-server" \
		"$HERE/programs/matchmaker/nakama-matchmaker-server/bin/nakama-matchmaker-server"; do
		if [ -x "$program" ]; then
			MATCHMAKER=$program
			break
		fi
	done
fi
if [ -z "$MATCHMAKER" ]; then
	MATCHMAKER=$(command -v nakama-matchmaker-server) || {
		echo "nakama-matchmaker-server not found: unpack it in programs/matchmaker, or set MATCHMAKER= in settings.env" >&2
		exit 2
	}
fi
# PostgreSQL's programs unpacked from Debian's packages into programs/postgresql
# need the libpq next to them; a PostgreSQL installed the usual way does not.
for lib in "$HERE"/programs/postgresql/usr/lib/*-linux-gnu; do
	if [ -d "$lib" ]; then
		LD_LIBRARY_PATH="$lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
		export LD_LIBRARY_PATH
	fi
done
# After a crash or a reboot, PostgreSQL's lock (postmaster.pid) can be left
# behind naming a PID that another program now has; PostgreSQL then refuses
# to start and a service restarts it over and over. Before running a server,
# keep the lock only while that PID works in this server's database folder,
# and otherwise move it aside (renamed, not deleted).
if [ "$1" = run ] && [ -n "$2" ]; then
	db="$HERE/config/servers/$2/postgres"
	lock="$db/postmaster.pid"
	if [ -f "$lock" ]; then
		pid=$(head -n 1 "$lock" | tr -dc 0-9)
		if [ -z "$pid" ] || [ "$(readlink "/proc/$pid/cwd" 2>/dev/null)" != "$(readlink -f "$db")" ]; then
			mv "$lock" "$lock.stale-$(date +%Y%m%d-%H%M%S)" &&
				echo "server.sh: moved aside a stale PostgreSQL lock ($lock; PID ${pid:-none} is not this server's database)" >&2
		fi
	fi
fi
# Nakama sends anonymous usage statistics to Heroic Labs unless this is 0.
NAKAMA_TELEMETRY=${NAKAMA_TELEMETRY:-0}
export NAKAMA_TELEMETRY
exec "$MATCHMAKER" --config "$HERE/config" "$@"
