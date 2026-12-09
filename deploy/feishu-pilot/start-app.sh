#!/bin/sh
set -eu

SESSION_KEY=$(cat /run/i3-secrets/session-key)
I3_SESSION_INGRESS_SHA256=$(cat /run/i3-secrets/ingress-sha256)
test "${#SESSION_KEY}" -ge 32
test "${#I3_SESSION_INGRESS_SHA256}" -eq 64
export SESSION_KEY I3_SESSION_INGRESS_SHA256

until wget -q -T 2 -O /dev/null "$DAPR_HTTP_ENDPOINT/v1.0/healthz/outbound"; do
  sleep 1
done
exec i3-composer
