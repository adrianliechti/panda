#!/usr/bin/env bash
# Runs the same WebDriver client suites, a benchmark and screenshots against
# panda and against Chromium, and writes a side-by-side report to results/.
# See README.md for what it needs.
set -euo pipefail
cd "$(dirname "$0")"
HERE=$PWD
ROOT=$(cd ../.. && pwd)

: "${CHROME_BIN:=/opt/pw-browsers/chromium}"
: "${CHROMEDRIVER:=chromedriver}"
: "${PYTHON:=python3}"
export CHROME_BIN
export SITE_PORT=${SITE_PORT:-8765} PANDA_PORT=${PANDA_PORT:-4444} CHROMEDRIVER_PORT=${CHROMEDRIVER_PORT:-9515}
export RESULTS_DIR=$HERE/results
mkdir -p "$RESULTS_DIR" bin

echo "building panda"
(cd "$ROOT" && go build -o "$HERE/bin/panda" ./cmd/panda)
[ -d js/node_modules ] || (cd js && npm install --silent --no-audit --no-fund)
"$PYTHON" -c 'import selenium, PIL' 2>/dev/null || {
  echo "$PYTHON needs selenium and pillow: $PYTHON -m pip install -r py/requirements.txt" >&2
  exit 1
}
echo "Chromium: $("$CHROME_BIN" --version)   chromedriver: $("$CHROMEDRIVER" --version | cut -d' ' -f2)"

pids=()
trap 'kill "${pids[@]}" 2>/dev/null || true' EXIT
"$PYTHON" -m http.server "$SITE_PORT" --bind 127.0.0.1 --directory site >/dev/null 2>&1 &
pids+=($!)
start_panda() {
  bin/panda driver -addr "127.0.0.1:$PANDA_PORT" 2>>"$RESULTS_DIR/panda-driver.log" &
  panda_pid=$!
  pids+=($panda_pid)
}
start_panda
"$CHROMEDRIVER" --port="$CHROMEDRIVER_PORT" --allowed-ips=127.0.0.1 >"$RESULTS_DIR/chromedriver.log" 2>&1 &
pids+=($!)
sleep 1

# Chrome runs twice: as shipped, and with the back/forward cache off (its
# BiDi layer loses a page restored from it).
for cfg in panda chrome chrome-nobfcache; do
  target=$cfg nobf=
  [ "$cfg" = chrome-nobfcache ] && target=chrome nobf=1
  for suite in sel_smoke sel_bidi; do
    st=0
    (cd py && NO_BFCACHE=$nobf TARGET=$target RESULTS="$RESULTS_DIR/$suite-$cfg.json" \
      timeout 300 "$PYTHON" "$suite.py" >"$RESULTS_DIR/$suite-$cfg.log" 2>&1) || st=$?
    echo "$suite  $cfg  exit $st"
  done
  for suite in wdio_smoke pptr_smoke; do
    st=0
    (cd js && NO_BFCACHE=$nobf TARGET=$target RESULTS="$RESULTS_DIR/$suite-$cfg.json" \
      timeout 300 node "$suite.mjs" >"$RESULTS_DIR/$suite-$cfg.log" 2>&1) || st=$?
    echo "$suite  $cfg  exit $st"
  done
done

# A fresh panda driver for the benchmark, so its memory starts from idle.
kill "$panda_pid" && wait "$panda_pid" 2>/dev/null || true
start_panda
sleep 1
for target in panda chrome; do
  (cd js && TARGET=$target timeout 300 node bench.mjs >/dev/null && TARGET=$target timeout 120 node shots.mjs >/dev/null)
done
"$PYTHON" compare.py >"$RESULTS_DIR/report.md"
"$PYTHON" compose.py
echo "report: $RESULTS_DIR/report.md"
