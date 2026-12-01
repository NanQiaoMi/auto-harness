#!/bin/sh
# Run the benchmark set and write a benchstat-comparable file.
#
#   scripts/bench.sh                 # 6 runs into /tmp/harness-bench.txt
#   scripts/bench.sh 10 out.txt      # custom run count and output
#
# Compare two files with benchstat:
#
#   go install golang.org/x/perf/cmd/benchstat@latest
#   benchstat before.txt after.txt
set -eu

runs="${1:-6}"
out="${2:-/tmp/harness-bench.txt}"
packages="./contextmgr ./eval ./plugins ./rpc ./telemetrybackend/snappy ./telemetrybackend/prompb ./session ./tools"

: >"$out"
for package in $packages; do
  go test "$package" -run '^$' -bench . -benchmem -count "$runs" >>"$out"
done
echo "wrote $out ($(grep -c '^Benchmark' "$out") measurements)"
