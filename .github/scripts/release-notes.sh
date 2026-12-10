#!/bin/sh
# Prints the GitHub Release notes for a tag: the tag's section of CHANGELOG.md
# (summary, Highlights, breaking changes, the change list; see "Changelog and
# release notes" in CONTRIBUTING.md), then the links every release carries.
#
#   sh .github/scripts/release-notes.sh v0.31.0 > notes.md
#
# Fails when CHANGELOG.md has no section for the tag, so a release never goes
# out with empty notes.
set -eu

tag=${1:?usage: release-notes.sh <tag>}

section=$(awk -v h="## [$tag]" '
  index($0, h) == 1 { found = 1; next }
  found && /^## \[/ { exit }
  found
' CHANGELOG.md | sed '/./,$!d')

if [ -z "$section" ]; then
  echo "release-notes: CHANGELOG.md has no section for $tag" >&2
  exit 1
fi

# The release below this one, for the compare link.
prev=$(sed -nE 's/^## \[(v[0-9][^]]*)\].*/\1/p' CHANGELOG.md |
  awk -v t="$tag" 'found { print; exit } $0 == t { found = 1 }')
if [ -n "$prev" ]; then
  changes="https://github.com/qumo-dev/gomoqt/compare/$prev...$tag"
else
  changes="https://github.com/qumo-dev/gomoqt/blob/$tag/CHANGELOG.md"
fi

cat <<EOF
$section

---

- **Install:** \`go get github.com/qumo-dev/gomoqt@$tag\` (Go); TypeScript: https://jsr.io/@qumo/moq
- **Docs:** https://gomoqt.pages.dev/ · API: https://pkg.go.dev/github.com/qumo-dev/gomoqt
- **All changes:** $changes
- **Community:** https://discord.gg/u25j99S9cZ
- **Relay built on gomoqt:** https://github.com/qumo-dev/qumo
- **Managed relays:** https://qumo-deploy.com
EOF
