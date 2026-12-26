#!/bin/sh
# Takes the pictures of the report again: `sh scripts/pictures.sh`. Needs Go, Chrome and ImageMagick.
# The report is the test's, with invented data (internal/report/page_test.go).
set -eu
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
REPORT_V4_OUT=$tmp go test -count=1 -run '^TestPageFixtures$' ./internal/report >/dev/null
chrome=$(command -v google-chrome-stable || command -v google-chrome || command -v chromium)
mkdir -p docs/public/pictures
shoot() {
	"$chrome" --headless=new --user-data-dir="$tmp/chrome" --allow-file-access-from-files --hide-scrollbars --window-size=1120,700 \
		--force-device-scale-factor=2 --virtual-time-budget=8000 --screenshot="$tmp/$1.png" "file://$tmp/large.html$2" 2>/dev/null
	magick "$tmp/$1.png" -crop 2240x1400+0+0 +repage -quality 82 "docs/public/pictures/$1.webp"
}
shoot report '#report'
shoot guide '#stop-2'
