#!/usr/bin/env bash
# Print the fact file with the case ids of one year (issue 293).
#
#   seed/graph/render-facts.sh <year> <facts-file>
#
# The records service seeds its cases with the year of the day its pod started (DSP-<year>-NNNN). The facts file in the repository names them with one year (2026),
# which is the form the README and the tests show. the bank installer reads the year of the records pod and loads the output of this script, so that the graph names
# the cases that exist. Only the year inside a case id (DSP-YYYY-NNNN) is changed. Nothing else is touched.
set -euo pipefail
YEAR=${1:-}; FILE=${2:-}
[[ "$YEAR" =~ ^[0-9]{4}$ ]] && [ -n "$FILE" ] || { echo "usage: $0 <year, four digits> <facts-file>" >&2; exit 2; }
[ -f "$FILE" ] || { echo "ERROR: no facts file $FILE" >&2; exit 2; }
sed -E "s/DSP-[0-9]{4}-([0-9]{4})/DSP-$YEAR-\1/g" "$FILE"
