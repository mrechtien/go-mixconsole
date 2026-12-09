#!/bin/bash
#
# Startup script for the MixGo service.
#
# Runs MixGo with the bootstrap configuration: MixGo lights the LEDs of the
# profiles in config/bootstrap.yml, waits for a profile switch (or uses the
# default profile after the timeout) and then joins the Wi-Fi network of the
# selected configuration itself. No network needs to be up before starting.
#
# Additional arguments are passed on to mixgo, e.g. --log-level debug.
# To bypass the profile selection run mixgo directly with --config <file>.
#
###
SCRIPT_DIR=$( cd -- "$( dirname -- "${BASH_SOURCE[0]}" )" &> /dev/null && pwd )

cd "${SCRIPT_DIR}/.." || exit 1
WORKDIR=$(pwd)
echo "Working directory ${WORKDIR}"

BOOTSTRAP='config/bootstrap.yml'

BINARY="${WORKDIR}/bin/mixgo"
if [ ! -x "${BINARY}" ]; then
    BINARY="${WORKDIR}/mixgo"
fi

echo "Using bootstrap: ${BOOTSTRAP}"
exec "${BINARY}" --bootstrap "${BOOTSTRAP}" "$@"
