#!/bin/bash

set -e

#check if first argument is there, set CHANNEL to it, otherwise default to latest
if [ -z "$CHANNEL" ]; then
    URL_PATH="latest/download"
else
    URL_PATH=download/$CHANNEL
fi

BASEDIR=$(dirname "$0")

wget --show-progress -q -O $BASEDIR/druid https://github.com/highcard-dev/druid-cli/releases/$URL_PATH/druid-runtime
wget --show-progress -q -O $BASEDIR/entrypoint.sh https://github.com/highcard-dev/druid-cli/releases/$URL_PATH/entrypoint.sh 
chmod +x $BASEDIR/druid

# Modify the PATH variable to prioritize /app/resources
export PATH=$BASEDIR:$PATH

exec bash $BASEDIR/entrypoint.sh $@
