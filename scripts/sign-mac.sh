#!/bin/sh
# Signs the app bundle $1 for other Macs. With NOTARIZE=1 Apple also checks it,
# through the App Store Connect login of `asc`.
# mygo build runs this before it packs the bundle.
set -eu
app=$1
sign() {
	codesign --force --options runtime --timestamp --sign "${SIGN_IDENTITY:-Developer ID Application}" "$1"
}
if ! security find-identity -v -p codesigning | grep -q "${SIGN_IDENTITY:-Developer ID Application}"; then
	echo "no Developer ID here: the app opens on this Mac alone"
	codesign --force --sign - "$app/Contents/Resources/bin/midwatch"
	codesign --force --sign - "$app"
	exit
fi
sign "$app/Contents/Resources/bin/midwatch"
sign "$app"
[ "${NOTARIZE:-}" = 1 ] || exit 0
dir=$(mktemp -d)
trap 'rm -r "${dir:?}"' EXIT
zip=$dir/Midwatch.zip
ditto -c -k --keepParent "$app" "$zip"
asc notarization submit --file "$zip" --wait --output table
xcrun stapler staple "$app"
