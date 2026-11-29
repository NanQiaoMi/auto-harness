# Breaking change

The `--json` output for `inspect` is now a top-level object:
{"version":2,"items":[...]}. It used to be a bare array. Scripts that
read the old array must read the `items` field instead.
