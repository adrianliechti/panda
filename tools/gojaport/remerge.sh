#!/bin/sh
# remerge.sh BASE_DIR NEW_DIR [pkg...]
#
# Three-way merges a new codemod output into the working tree:
#   base   = BASE_DIR/<pkg>/<file>  codemod output the working tree started from
#   theirs = NEW_DIR/<pkg>/<file>   codemod output to merge (newer goja-era
#                                   sources, or an improved codemod)
#   mine   = ./<pkg>/<file>         hand-fixed port
# Conflicts are left in the files with the usual markers.
set -e
base=$1; new=$2; shift 2
for pkg in "$@"; do
	for f in "$new/$pkg"/*.go; do
		name=$(basename "$f")
		mine="$pkg/$name"
		if [ ! -f "$mine" ]; then
			cp "$f" "$mine"
			echo "added   $mine"
			continue
		fi
		b="$base/$pkg/$name"
		if [ ! -f "$b" ]; then
			b=/dev/null
		fi
		if git merge-file -L mine -L base -L codemod "$mine" "$b" "$f"; then
			:
		else
			echo "CONFLICT $mine"
		fi
	done
done
