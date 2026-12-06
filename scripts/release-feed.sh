#!/usr/bin/env bash
set -euo pipefail

fail() { printf '%s\n' "$*" >&2; exit 1; }

case "${1:-}" in
  configure|prepare)
    base=${DESKTOP_UPDATE_URL%/}
    [[ "$base" =~ ^https://[[:alnum:].-]+(:[0-9]+)?(/[[:alnum:]./_~-]*)?$ ]] || fail 'DESKTOP_UPDATE_URL must be a public HTTPS directory URL'
    ;;
esac

case "${1:-}" in
  configure)
    : "${DESKTOP_UPDATE_PUBLIC_KEY:?}" "${TARGET:?}"
    case "$TARGET" in
      darwin-arm64)
        [[ "$GORCA_MACOS_SIGN_ID" == 'Developer ID Application: '* ]] || fail 'GORCA_MACOS_SIGN_ID must be a Developer ID Application identity'
        : "${NOTARY_KEYCHAIN:?}"
        ;;
      windows-amd64) ;;
      *) fail "Unsupported platform: $TARGET" ;;
    esac
    jq --arg base "$base" --arg key "$DESKTOP_UPDATE_PUBLIC_KEY" --arg target "$TARGET" \
      --arg identity "${GORCA_MACOS_SIGN_ID:-}" --arg keychain "${NOTARY_KEYCHAIN:-}" '
      .updates = {url: $base, publicKey: ($key | gsub("\\s"; "")), deltas: 0}
      | if $target == "darwin-arm64" then
          .macos.signingIdentity = $identity
          | .macos.notarize = {keychainProfile: "gorca-release", keychain: $keychain}
        else . end
      ' mygo.json > mygo.release.json
    mv mygo.release.json mygo.json
    ;;
  prepare)
    : "${VERSION:?}" "${ASSET_PREFIX:?}"
    mkdir publish
    for target in darwin-arm64 windows-amd64; do
      name="update-$target.json"
      archive="gorca-$VERSION-$target.tar.gz"
      dir="artifacts/$target"
      case "$target" in
        darwin-arm64) installer="gorca-$VERSION-arm64.dmg" ;;
        windows-amd64) installer="gorca-setup-$VERSION-amd64.exe" ;;
      esac
      [[ -s "$dir/$archive" && -s "$dir/$installer" ]] || fail "Missing archive or installer for $target"
      size=$(wc -c < "$dir/$archive" | tr -d '[:space:]')
      jq -e --arg version "$VERSION" --argjson size "$size" \
        --arg built "$base/$archive" --arg public "$base/$ASSET_PREFIX$archive" '
        if .version == $version and .size == $size and .url == $built
          and (.signature | type == "string" and test("^[A-Za-z0-9+/]{86}==$"))
          and ((.deltas // []) | length == 0) and ((.previous // []) | length == 0)
        then .url = $public else error("update manifest does not match signed build") end
        ' "$dir/$name" > "publish/$name"
    done
    jq -n --arg version "$VERSION" --arg prefix "$base/$ASSET_PREFIX" \
      '{version:$version, pub_date:(now | todate), urls:{"darwin-arm64":($prefix + "gorca-" + $version + "-arm64.dmg"), "windows-amd64":($prefix + "gorca-setup-" + $version + "-amd64.exe")}}' > publish/latest.json
    ;;
  publish)
    : "${VERSION:?}" "${ASSET_PREFIX:?}" "${DESKTOP_STORAGE_ENDPOINT:?}" "${DESKTOP_STORAGE_BUCKET:?}" "${AWS_ACCESS_KEY_ID:?}" "${AWS_SECRET_ACCESS_KEY:?}"
    [[ "$DESKTOP_STORAGE_ENDPOINT" == https://* ]] || fail 'Storage endpoint must use HTTPS'
    destination="s3://$DESKTOP_STORAGE_BUCKET/releases"
    for file in "artifacts/darwin-arm64/gorca-$VERSION-arm64.dmg" \
      "artifacts/windows-amd64/gorca-setup-$VERSION-amd64.exe" \
      "artifacts/darwin-arm64/gorca-$VERSION-darwin-arm64.tar.gz" \
      "artifacts/windows-amd64/gorca-$VERSION-windows-amd64.tar.gz"; do
      aws s3 cp "$file" "$destination/$ASSET_PREFIX${file##*/}" --endpoint-url "$DESKTOP_STORAGE_ENDPOINT" \
        --only-show-errors --cache-control 'public, max-age=31536000, immutable'
    done
    for name in update-darwin-arm64.json update-windows-amd64.json latest.json; do
      aws s3 cp "publish/$name" "$destination/$name" --endpoint-url "$DESKTOP_STORAGE_ENDPOINT" \
        --only-show-errors --content-type application/json --cache-control no-store
    done
    ;;
  *) fail 'Usage: bash scripts/release-feed.sh {configure|prepare|publish}' ;;
esac
