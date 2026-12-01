#!/bin/sh
# Copy the payload into a backup directory.
set -eu
mkdir -p backup
cp data/* backup/
