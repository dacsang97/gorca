#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
feed="$script_dir/release-feed.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"

export DESKTOP_UPDATE_URL=https://updates.example.test/releases VERSION=2.10.0 ASSET_PREFIX=222-1-
export DESKTOP_STORAGE_ENDPOINT=https://storage.example.test DESKTOP_STORAGE_BUCKET=fixture
export AWS_ACCESS_KEY_ID=fixture AWS_SECRET_ACCESS_KEY=fixture AWS_LOG="$work/uploads"
export PATH="$work/bin:$PATH"
mkdir bin
cat > bin/aws <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1 $2" == 's3 cp' && -s "$3" && "$4" == s3://fixture/releases/* ]]
printf '%s %s\n' "$3" "$4" >> "$AWS_LOG"
if [[ "${FAIL_DELTA:-}" && "$3" == *.delta ]]; then exit 1; fi
EOF
chmod +x bin/aws

signature=$(printf '%086d==' 0 | tr '0' 'A')
for target in darwin-arm64 windows-amd64; do
  dir="artifacts/$target"
  mkdir -p "$dir"
  case "$target" in
    darwin-arm64) installer="gorca-$VERSION-arm64.dmg" ;;
    windows-amd64) installer="gorca-setup-$VERSION-amd64.exe" ;;
  esac
  archive="gorca-$VERSION-$target.tar.gz"
  printf 'installer' > "$dir/$installer"
  printf 'full archive' > "$dir/$archive"
  jq -n --arg version "$VERSION" --arg url "$DESKTOP_UPDATE_URL/$archive" \
    --arg signature "$signature" '{version:$version,url:$url,size:12,signature:$signature}' \
    > "$dir/update-$target.json"
done

bash "$feed" prepare
bash "$feed" publish
[[ $(wc -l < "$AWS_LOG" | tr -d '[:space:]') == 7 ]]
jq -e --arg base "$DESKTOP_UPDATE_URL/$ASSET_PREFIX" --arg version "$VERSION" '
  .version == $version and .urls["darwin-arm64"] == ($base + "gorca-" + $version + "-arm64.dmg")
  and .urls["windows-amd64"] == ($base + "gorca-setup-" + $version + "-amd64.exe")
' publish/latest.json >/dev/null
rm -r publish

# A later release may have a patch on only one platform. Legacy archive URLs must not change.
mac=artifacts/darwin-arm64
manifest="$mac/update-darwin-arm64.json"
delta="gorca-2.9.0-to-$VERSION-darwin-arm64.delta"
printf 'patch' > "$mac/$delta"
jq --arg delta "$DESKTOP_UPDATE_URL/$delta" --arg old "$DESKTOP_UPDATE_URL/111-1-gorca-2.8.0-darwin-arm64.tar.gz" '
  .deltas = [{from:"2.9.0",url:$delta,size:5,signature:.signature}]
  | .previous = [{version:"2.8.0",url:$old,size:11,signature:.signature}]
' "$manifest" > valid.json
cp valid.json "$manifest"
bash "$feed" prepare
jq -e --slurpfile built "$manifest" --arg prefix "$DESKTOP_UPDATE_URL/$ASSET_PREFIX" '
  .url == ($prefix + ($built[0].url | split("/") | last))
  and (.deltas[0].url == ($prefix + ($built[0].deltas[0].url | split("/") | last)))
  and (del(.url, .deltas[0].url) == ($built[0] | del(.url, .deltas[0].url)))
' publish/update-darwin-arm64.json >/dev/null

: > "$AWS_LOG"
bash "$feed" publish
printf '%s\n' \
  "artifacts/darwin-arm64/gorca-$VERSION-arm64.dmg s3://fixture/releases/${ASSET_PREFIX}gorca-$VERSION-arm64.dmg" \
  "artifacts/windows-amd64/gorca-setup-$VERSION-amd64.exe s3://fixture/releases/${ASSET_PREFIX}gorca-setup-$VERSION-amd64.exe" \
  "artifacts/darwin-arm64/gorca-$VERSION-darwin-arm64.tar.gz s3://fixture/releases/${ASSET_PREFIX}gorca-$VERSION-darwin-arm64.tar.gz" \
  "artifacts/windows-amd64/gorca-$VERSION-windows-amd64.tar.gz s3://fixture/releases/${ASSET_PREFIX}gorca-$VERSION-windows-amd64.tar.gz" \
  "$mac/$delta s3://fixture/releases/$ASSET_PREFIX$delta" \
  'publish/update-darwin-arm64.json s3://fixture/releases/update-darwin-arm64.json' \
  'publish/update-windows-amd64.json s3://fixture/releases/update-windows-amd64.json' \
  'publish/latest.json s3://fixture/releases/latest.json' > expected
cmp expected "$AWS_LOG"

: > "$AWS_LOG"
if FAIL_DELTA=1 bash "$feed" publish; then
  echo 'publish succeeded after the delta upload failed' >&2
  exit 1
fi
head -n 5 expected > expected-failed
cmp expected-failed "$AWS_LOG"

reject() {
  rm -r publish
  if bash "$feed" prepare > rejection 2>&1; then
    echo "prepare accepted $1" >&2
    exit 1
  fi
  grep -Fq "$2" rejection
}
jq '.deltas[0].url |= sub("/releases/"; "/elsewhere/")' valid.json > "$manifest"
reject 'a delta outside the feed directory' 'update manifest does not match signed build'
cp valid.json "$manifest"
printf 'wrong size' > "$mac/$delta"
reject 'a delta with the wrong size' 'Incorrect delta size'
rm "$mac/$delta"
reject 'a delta with no package artifact' 'Missing delta'
