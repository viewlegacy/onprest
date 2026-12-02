#!/usr/bin/env bash

# The public archive matrix has one source of truth. Consumers use the
# slash-separated values for GOOS/GOARCH and replace / with - for asset names.
ONPREST_RELEASE_TARGETS=(
	"linux/amd64"
	"linux/arm64"
	"darwin/amd64"
	"darwin/arm64"
	"windows/amd64"
)

if [[ -n ${RELEASE_TARGETS:-} ]]; then
	for target in $RELEASE_TARGETS; do
		if [[ " ${ONPREST_RELEASE_TARGETS[*]} " != *" $target "* ]]; then
			echo "unknown release target: $target" >&2
			exit 1
		fi
	done
	read -r -a ONPREST_RELEASE_TARGETS <<<"$RELEASE_TARGETS"
fi
