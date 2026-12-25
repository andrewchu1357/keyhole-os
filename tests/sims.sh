#!/bin/sh
# Start pretend Keyholes for working on the page: sims.sh <program> <folder>
bin=$1 dir=$2
rm -rf "$dir/ready" "$dir/new" "$dir/plain"
mkdir -p "$dir/ready/files" "$dir/new" "$dir/plain"
echo '#!/bin/sh' > "$dir/ready/files/backup.sh"; mkdir -p "$dir/ready/files/photos/summer" "$dir/ready/files/logs"
printf 'Greenhouse notes\n\nWater on Tuesdays.\n' > "$dir/ready/files/notes.txt"; head -c 1400000 /dev/zero > "$dir/ready/files/photos/fern.jpg"
"$bin" -dir "$dir/ready" -ui web/src -owner open-sesame -listen 127.0.0.1:18090 2> "$dir/ready.log" & echo $! > "$dir/pids"
"$bin" -dir "$dir/new" -ui web/src -board "Raspberry Pi Zero W Rev 1.1" -listen 127.0.0.1:18091 2> "$dir/new.log" & echo $! >> "$dir/pids"
"$bin" -dir "$dir/plain" -ui web/src -board "Raspberry Pi Zero Rev 1.3" -listen 127.0.0.1:18092 2> "$dir/plain.log" & echo $! >> "$dir/pids"
