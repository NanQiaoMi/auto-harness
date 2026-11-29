#!/usr/bin/env bash
set -eu

src=$1
dest=$2

mkdir -p $dest
for file in $(ls $src); do
  cp $src/$file $dest/$file
done
