#!/usr/bin/env bash
set -euo pipefail

mkdir -p dist
go mod tidy
go build -buildmode=c-shared -o dist/request-audit.so .
