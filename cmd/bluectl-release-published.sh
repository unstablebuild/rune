#!/bin/bash
# Report whether a bluectl package version is already published, so dist.sh
# reruns skip platforms an earlier run uploaded instead of failing on them.
#
# Usage: bluectl-release-published.sh <package> <version> <git-head>
#   Requires BLUECTL_CONFIG_DIR, the env+os+arch config the upload uses.
#
# Exit status:
#   0  the version is published from <git-head>; the upload can be skipped
#   1  the version is not published; upload it
#   2  the version is published from another commit, or bluectl failed. A
#      different artifact already owns the version, so neither skipping nor
#      uploading is safe.
set -u

if [[ $# -ne 3 ]]; then
	echo "usage: $0 <package> <version> <git-head>" >&2
	exit 2
fi
package="$1"
version="$2"
head="$3"
: "${BLUECTL_CONFIG_DIR:?BLUECTL_CONFIG_DIR is not set.}"

# Metadata filters do not match release metadata, so select the version
# with a template instead.
template='{{if eq .Version "'"$version"'"}}{{index .Metadata "git-head"}}{{"\n"}}{{end}}'
if ! listing="$(bluectl -c "$BLUECTL_CONFIG_DIR" release list -F "$template" "$package")"; then
	echo "$package@$version: could not list published releases" >&2
	exit 2
fi
published="$(tr -d '[:space:]' <<<"$listing")"

if [[ -z "$published" ]]; then
	exit 1
fi
if [[ "$published" == "$head" ]]; then
	exit 0
fi
echo "$package@$version: already published from commit $published, not $head; delete it first to re-publish" >&2
exit 2
