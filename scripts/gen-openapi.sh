#!/bin/sh
# Usage: SWAG=<swag> OAPI_CODEGEN=<oapi-codegen> gen-openapi.sh
# Generates cmd/sample/openapi.json from the annotations in cmd/sample, and
# the client in cmd/sample/sdk from that document. `make gen` runs it.
set -eu
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
"$SWAG" init --quiet -d cmd/sample -g openapi.go --requiredByDefault --outputTypes json -o "$tmp"
(cd tools/openapi3 && go run .) <"$tmp/swagger.json" >"$tmp/openapi.json"
"$OAPI_CODEGEN" -config cmd/sample/sdk/oapi-codegen.yaml -o "$tmp/client.gen.go" "$tmp/openapi.json"
cp "$tmp/openapi.json" cmd/sample/openapi.json
cp "$tmp/client.gen.go" cmd/sample/sdk/client.gen.go
