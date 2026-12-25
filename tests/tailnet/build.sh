#!/bin/bash
# Builds the pretend tailnet that the "tailnet" part of tests/extras.py uses.
# It needs Tailscale's source, which build.sh fetches.
set -e
cd "$(dirname "$0")/../../cache/tailscale"
mkdir -p testnet
cmp -s ../../tests/tailnet/main.go testnet/main.go && [ -x testnet/testnet ] && exit
cp ../../tests/tailnet/main.go testnet/
GOFLAGS=-mod=mod go build -tags testnet -o testnet/testnet ./testnet
