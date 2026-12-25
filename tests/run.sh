#!/bin/bash
# Run emulated-board tests side by side, three at a time, and sum up.
#   tests/run.sh wifi:zero-w:setup system:zero-w:use ...
# Output goes to cache/vm/<test>-<board>-<part>.out
{ # so that bash has read all of it before it starts, and it can be edited meanwhile
cd "$(dirname "$0")"; export PYTHONDONTWRITEBYTECODE=1
V=$(cd .. && pwd)/cache/vm; mkdir -p "$V"
case " $* " in *:tailnet\ *) PATH=$HOME/.local/go/bin:$PATH tailnet/build.sh || exit ;; esac
one() {
  IFS=: read -r t b p <<<"$1"; n=$t-$b-$p
  timeout 600 python3 "$t.py" "$b" "$2/${n/-again/-first}" "$p" > "$2/$n.out" 2>&1; echo "exit $?" >> "$2/$n.out"
}
export -f one
for x in "$@"; do rm -f "$V/${x//:/-}.out"; done
printf '%s\n' "$@" | xargs -P "${JOBS:-3}" -I{} bash -c 'one "$1" "$2"' _ {} "$V"
for x in "$@"; do n=${x//:/-}; tail -n 2 "$V/$n.out" | head -1; [ "$(tail -n 1 "$V/$n.out")" != "exit 124" ] || echo "FAIL $n: cut off after 10 minutes, not finished"; grep -A12 FAIL "$V/$n.out" | cut -c1-700; done
exit; }
