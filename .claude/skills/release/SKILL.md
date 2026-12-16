---
name: release
description: Cut a gomoqt release (the Go module, and @qumo/moq on JSR when it changed) - turn [Unreleased] in CHANGELOG.md into the next version's section, with its announcement-ready summary and Highlights, and open the release PR.
---

# Cutting a gomoqt release

A release is one PR that changes `CHANGELOG.md`, and `moq-web/deno.json` when
`@qumo/moq` ships too. Once it merges, `tag-release.yml` tags `vX.Y.Z` (and
`moq-web-vX.Y.Z`) and runs `release.yml` (the GitHub Release, whose notes are
the section this PR writes) and `jsr-publish.yml`.

1. **Start from current main** in a new branch (`chore/release-vX.Y.Z`).
2. **Pick the version** by semver from the entries: a breaking change raises
   the minor while the major is 0, a feature raises the minor, fixes alone the
   patch.
3. **Decide whether `@qumo/moq` ships.** If any entry touches `moq-web`, set
   `moq-web/deno.json`'s `version` to the same `X.Y.Z`; the JSR package then
   publishes at the Go module's version. A Go-only release leaves it alone.
4. **Move the `[Unreleased]` entries** under `## [vX.Y.Z] - YYYY-MM-DD`, and
   leave an empty `## [Unreleased]` above it. Drop entries with no
   user-facing change (unexported types, test-only work), and say so in the PR.
5. **Write the summary and Highlights** at the top of the section, in the
   order and wording rules of "Changelog and release notes" in CONTRIBUTING.md:
   - The summary: one or two sentences on what the release brings and who
     should upgrade; say when `@qumo/moq` ships at the same version.
   - Highlights: up to three entries a user would care about, each one line
     in plain words: what they can now do or what stopped breaking. No PR
     numbers; name exported identifiers exactly. Leave Highlights out when
     nothing is worth announcing.
   - Then the `> **Breaking for …**` lines, then the Added/Changed/Removed/Fixed
     list, breaking entries starting with **BREAKING:**.
6. **Preview** with `sh .github/scripts/release-notes.sh vX.Y.Z` and check it
   reads as a post on its own.
7. **Open the PR** titled `chore: release vX.Y.Z`. In its body: what merging
   does (the tags and what they publish), the versions, the preview of the
   notes, and anything breaking with its known dependents (qumo). Do not
   merge it.
