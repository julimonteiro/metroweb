#!/bin/sh
# Build the APK to publish: no server address inside, named after its version.
# Sign every release with the same key (~/.android/debug.keystore): Android only
# updates an app over itself when the key matches. Keep a copy of that file.
set -e
cd "$(dirname "$0")"
./gradlew --offline -q assembleDebug -PnoHost
v=$(sed -n "s/.*versionName '\(.*\)'.*/\1/p" app/build.gradle)
cp app/build/outputs/apk/debug/app-debug.apk "app/build/metroweb-$v.apk"
echo "app/build/metroweb-$v.apk"
echo "publish with: gh release create v$v android/app/build/metroweb-$v.apk --title v$v --notes '...'"
