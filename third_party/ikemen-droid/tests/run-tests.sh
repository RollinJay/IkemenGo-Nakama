#!/bin/sh
# Runs the app's plain-Java tests (no Android, no Gradle): a JDK 8 or later
# is all they need.
#   sh third_party/ikemen-droid/tests/run-tests.sh
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
javac -encoding UTF-8 -d "$out" \
	"$here/../app/src/main/java/org/libsdl/app/GameFolder.java" \
	"$here/GameFolderTest.java"
java -cp "$out" org.libsdl.app.GameFolderTest
