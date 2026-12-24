#!/usr/bin/env bash
# Desktop update feed on GitHub Releases.
#
#   configure  points mygo.json at this repository's releases (tags vX.Y.Z), so
#              the build signs manifests whose archives live on the release.
#              The Linux package has no feed: dpkg installs and updates it.
#   verify     checks every built manifest against the release it is uploaded to,
#              and that the Linux package is there.
#   check-published
#              checks manifests downloaded from a published release against
#              the assets of that release, before a manual bridge.
#   bridge     copies the published manifests to the legacy storage feed, so apps
#              installed before the move to GitHub update onto it. Run it only
#              after the GitHub release is public: the manifests link there.
set -euo pipefail

fail() { printf '%s\n' "$*" >&2; exit 1; }

# Targets whose installed apps update themselves from a signed manifest. linux-amd64 ships only
# its Debian package (MyGo's updater does not run from /opt, where dpkg puts the app).
targets=(darwin-arm64 windows-amd64)

repo=${GITHUB_REPOSITORY:-}
[[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || fail 'GITHUB_REPOSITORY must name the owner/repo that holds the releases'

case "${1:-}" in
  configure)
    : "${TARGET:?}"
    if [[ "$TARGET" == linux-amd64 ]]; then exit 0; fi
    : "${DESKTOP_UPDATE_PUBLIC_KEY:?}"
    case "$TARGET" in
      darwin-arm64)
        [[ "$GORCA_MACOS_SIGN_ID" == 'Developer ID Application: '* ]] || fail 'GORCA_MACOS_SIGN_ID must be a Developer ID Application identity'
        : "${NOTARY_KEYCHAIN:?}"
        ;;
      windows-amd64) ;;
      *) fail "Unsupported platform: $TARGET" ;;
    esac
    jq --arg repo "$repo" --arg key "$DESKTOP_UPDATE_PUBLIC_KEY" --arg target "$TARGET" \
      --arg identity "${GORCA_MACOS_SIGN_ID:-}" --arg keychain "${NOTARY_KEYCHAIN:-}" '
      .updates = {github: $repo, publicKey: ($key | gsub("\\s"; "")), deltas: 1}
      | if $target == "darwin-arm64" then
          .macos.signingIdentity = $identity
          | .macos.notarize = {keychainProfile: "gorca-release", keychain: $keychain}
        else . end
      ' mygo.json > mygo.release.json
    mv mygo.release.json mygo.json
    ;;
  verify)
    : "${VERSION:?}"
    base="https://github.com/$repo/releases/download/v$VERSION"
    for target in "${targets[@]}"; do
      dir="artifacts/$target"
      manifest="$dir/update-$target.json"
      archive="gorca-$VERSION-$target.tar.gz"
      case "$target" in
        darwin-arm64) installer="gorca-$VERSION-arm64.dmg" ;;
        windows-amd64) installer="gorca-setup-$VERSION-amd64.exe" ;;
      esac
      [[ -s "$manifest" && -s "$dir/$archive" && -s "$dir/$installer" ]] || fail "Missing manifest, archive or installer for $target"
      size=$(wc -c < "$dir/$archive" | tr -d '[:space:]')
      jq -e --arg version "$VERSION" --argjson size "$size" --arg base "$base" --arg archive "$archive" --arg target "$target" '
        def signature: type == "string" and test("^[A-Za-z0-9+/]{86}==$");
        def semver: split(".") | map(tonumber);
        def valid_delta:
          (.from | type == "string"
            and test("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$")
            and (semver < ($version | semver)))
          and .url == ($base + "/gorca-\(.from)-to-\($version)-\($target).delta")
          and (.size | type == "number" and . > 0 and . < $size and floor == .)
          and (.signature | signature);
        .version == $version and .size == $size and .url == ($base + "/" + $archive)
          and (.signature | signature)
          and (.deltas == null or (.deltas | type == "array" and length <= 1 and all(.[]; valid_delta)))
        ' "$manifest" > /dev/null || fail "update-$target.json does not match the signed build of v$VERSION"
      while IFS=$'\t' read -r filename expected_size; do
        [[ -n "$filename" ]] || continue
        [[ -s "$dir/$filename" ]] || fail "Missing delta $filename for $target"
        [[ $(wc -c < "$dir/$filename" | tr -d '[:space:]') == "$expected_size" ]] || fail "Incorrect delta size for $target"
      done < <(jq -r '.deltas[]? | [(.url | split("/") | last), .size] | @tsv' "$manifest")
    done
    [[ -s "artifacts/linux-amd64/gorca_${VERSION}_amd64.deb" ]] || fail "Missing Linux package gorca_${VERSION}_amd64.deb"
    ;;
  check-published)
    # The manifests downloaded from a published release, in artifacts/<target>/,
    # must name files that release holds, at their sizes. release-assets.json is
    # `gh release view --json assets` of that release.
    : "${VERSION:?}"
    base="https://github.com/$repo/releases/download/v$VERSION"
    [[ -s release-assets.json ]] || fail 'Missing release-assets.json'
    for target in "${targets[@]}"; do
      manifest="artifacts/$target/update-$target.json"
      [[ -s "$manifest" ]] || fail "Release v$VERSION has no update-$target.json"
      jq -e --arg version "$VERSION" --arg base "$base" --slurpfile release release-assets.json '
        def signature: type == "string" and test("^[A-Za-z0-9+/]{86}==$");
        # Bind before testing: jq 1.8 reads `a and b as $x | c` as `(a and b) as $x | c`.
        def hosted: .size as $size | (.url | split("/") | last) as $name
          | (.url | startswith($base + "/"))
            and any($release[0].assets[]; .name == $name and .size == $size);
        .version == $version and (.signature | signature) and hosted
          and ((.deltas // []) | all(.[]; (.signature | signature) and hosted))
        ' "$manifest" > /dev/null || fail "update-$target.json does not match the published release v$VERSION"
    done
    ;;
  bridge)
    : "${VERSION:?}"
    if [[ -z "${DESKTOP_STORAGE_BUCKET:-}" || -z "${DESKTOP_STORAGE_ENDPOINT:-}" || -z "${AWS_ACCESS_KEY_ID:-}" || -z "${AWS_SECRET_ACCESS_KEY:-}" ]]; then
      echo 'Legacy storage feed is not configured; skipping the bridge.'
      exit 0
    fi
    [[ "$DESKTOP_STORAGE_ENDPOINT" == https://* ]] || fail 'Storage endpoint must use HTTPS'
    destination="s3://$DESKTOP_STORAGE_BUCKET/releases"
    for target in "${targets[@]}"; do
      aws s3 cp "artifacts/$target/update-$target.json" "$destination/update-$target.json" \
        --endpoint-url "$DESKTOP_STORAGE_ENDPOINT" --only-show-errors \
        --content-type application/json --cache-control no-store
    done
    ;;
  *) fail 'Usage: bash scripts/release-feed.sh {configure|verify|check-published|bridge}' ;;
esac
