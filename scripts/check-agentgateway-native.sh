#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
set -eu

: "${FLEETDIFF_BIN:?set FLEETDIFF_BIN to the source or packaged executable}"
: "${RUNNER_TEMP:?run this native both-database gate on a hosted Linux runner}"
test "$(uname -s)" = Linux
test "$(uname -m)" = x86_64
runtime="$RUNNER_TEMP/agentgateway-1.8.1"
mkdir -p "$runtime"
curl --fail --location --silent --show-error --retry 3 \
  https://github.com/agentgateway/agentgateway/releases/download/v1.8.1/agentgateway-linux-amd64 \
  --output "$runtime/agentgateway"
printf '%s  %s\n' \
  69ed119d794b772eaeab84e7384043a8557c3b336c7a1988284ad682549bb191 \
  "$runtime/agentgateway" | sha256sum --check -
chmod 700 "$runtime/agentgateway"
docker pull postgres@sha256:3645570cccdfa447589da9f57dd740faa29b30938e861289a5574b6ca6b03826
export FLEETDIFF_AGENTGATEWAY_BIN="$runtime/agentgateway"
export FLEETDIFF_AGENTGATEWAY_NATIVE=1
export FLEETDIFF_AGENTGATEWAY_EVIDENCE="${FLEETDIFF_AGENTGATEWAY_EVIDENCE:-$RUNNER_TEMP/agentgateway-native-evidence}"
python3 -B -m unittest discover -s examples/litellm-spend -p test_agentgateway_native.py -v
