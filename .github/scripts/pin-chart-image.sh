#!/usr/bin/env bash
# Writes a release's image digest into the chart's values.yaml, so that the
# packaged chart pins its image. Usage: pin-chart-image.sh <chart-dir> <digest>
set -euo pipefail

chart="$1"
digest="$2"
values="${chart}/values.yaml"

if [[ ! "${digest}" =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "::error::Not an image digest: '${digest}'" >&2
  exit 1
fi

sed -i "/^image:\$/,/^[^[:space:]#]/ s/^  digest: \"\"\$/  digest: ${digest}/" "${values}"

if ! grep --quiet --fixed-strings --line-regexp "  digest: ${digest}" "${values}"; then
  echo "::error::${values} has no empty image.digest to write to" >&2
  exit 1
fi
