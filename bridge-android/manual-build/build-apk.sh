#!/bin/sh
# Build MANUAL APK tanpa Gradle (jalur darurat/reproduksi).
#
# Dipakai ketika Gradle tidak bisa jalan di mesin build (di VM ini,
# komunikasi daemon Gradle gagal — lihat laporan tahap bridge), padahal
# kode sumbernya sama persis dengan yang dibangun Gradle. Di mesin
# normal, cara utama tetap: ./gradlew assembleDebug (lihat README.md).
#
# Prasyarat (variabel lingkungan):
#   JAVA_HOME   -> JDK 17
#   ANDROID_HOME -> Android SDK dengan platforms;android-34 dan
#                    build-tools;34.0.0
#   KOTLINC_HOME -> distribusi Kotlin compiler 1.9.22 (kotlinc/bin)
#
# Langkah: kotlinc (sumber + BuildConfig.java manual) -> aapt2
# compile/link (manifest + resources) -> d8 (dex + kotlin-stdlib) ->
# zipalign -> apksigner (debug key). Hasil: app-debug.apk di folder
# yang sama dengan keluaran Gradle.
set -eu
cd "$(dirname "$0")/.."

: "${JAVA_HOME:?JAVA_HOME harus menunjuk JDK 17}"
: "${ANDROID_HOME:?ANDROID_HOME harus menunjuk Android SDK}"
: "${KOTLINC_HOME:?KOTLINC_HOME harus menunjuk distribusi kotlinc 1.9.22}"

export PATH="$JAVA_HOME/bin:$PATH"
BUILD_DIR="${BUILD_DIR:-/tmp/salira-bridge-manual-build}"
OUT_DIR="app/build/outputs/apk/debug"
ANDROID_JAR="$ANDROID_HOME/platforms/android-34/android.jar"
BUILD_TOOLS="$ANDROID_HOME/build-tools/34.0.0"

rm -rf "$BUILD_DIR"
mkdir -p "$BUILD_DIR/classes" "$BUILD_DIR/dex" "$OUT_DIR"

# 1) Kompilasi Kotlin (+ BuildConfig manual, yang TIDAK ada di src/main
#    supaya tidak bentrok dengan BuildConfig hasil AGP).
"$KOTLINC_HOME/bin/kotlinc" \
  -cp "$ANDROID_JAR" \
  -d "$BUILD_DIR/classes" \
  app/src/main/java/id/salira/bridge/*.kt \
  manual-build/BuildConfig.java

# 2) Kompilasi + link resources dan manifest. aapt2 link butuh atribut
#    package di manifest, sedangkan manifest sumber sengaja tanpa
#    package (namespace berasal dari build.gradle.kts untuk AGP),
#    jadi salinan sementara dengan package ditambahkan hanya untuk
#    jalur manual ini; manifest sumber tidak diubah.
sed 's|<manifest |<manifest package="id.salira.bridge" |' \
  app/src/main/AndroidManifest.xml > "$BUILD_DIR/AndroidManifest.xml"
"$BUILD_TOOLS/aapt2" compile --dir app/src/main/res -o "$BUILD_DIR/compiled.zip"
"$BUILD_TOOLS/aapt2" link \
  -o "$BUILD_DIR/app-unaligned.apk" \
  --manifest "$BUILD_DIR/AndroidManifest.xml" \
  --min-sdk-version 26 --target-sdk-version 34 \
  --version-code 11 --version-name "1.1.0" \
  -I "$ANDROID_JAR" \
  --auto-add-overlay \
  "$BUILD_DIR/compiled.zip"

# 3) Dex: kelas aplikasi + kotlin-stdlib. Kelas dikemas dulu menjadi
#    jar yang hanya berisi file .class, karena d8 menolak direktori
#    yang berisi file .kotlin_module hasil kotlinc.
python3 - "$BUILD_DIR/classes" "$BUILD_DIR/classes.jar" <<'PYEOF'
import os, sys, zipfile
src_dir, jar_path = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(jar_path, "w", zipfile.ZIP_DEFLATED) as z:
    for root, _, files in os.walk(src_dir):
        for f in files:
            if f.endswith(".class"):
                full = os.path.join(root, f)
                z.write(full, os.path.relpath(full, src_dir))
PYEOF
"$BUILD_TOOLS/d8" --release --min-api 26 --lib "$ANDROID_JAR" \
  --output "$BUILD_DIR/dex" \
  "$BUILD_DIR/classes.jar" \
  "$KOTLINC_HOME/lib/kotlin-stdlib.jar"

# 4) Masukkan classes.dex (tanpa kompresi, supaya zipalign bisa
#    meratakannya) ke APK hasil link.
python3 - "$BUILD_DIR/app-unaligned.apk" "$BUILD_DIR/dex" <<'PYEOF'
import glob, os, sys, zipfile
apk_path, dex_dir = sys.argv[1], sys.argv[2]
tmp = apk_path + ".tmp"
with zipfile.ZipFile(apk_path, "r") as zin, zipfile.ZipFile(tmp, "w", zipfile.ZIP_DEFLATED) as zout:
    for item in zin.infolist():
        zout.writestr(item, zin.read(item.filename))
    for dex in sorted(glob.glob(os.path.join(dex_dir, "classes*.dex"))):
        zout.write(dex, os.path.basename(dex), compress_type=zipfile.ZIP_STORED)
os.replace(tmp, apk_path)
PYEOF

# 5) Ratakan + tandatangani dengan debug key (dibuat sekali, dipakai
#    ulang kalau sudah ada).
KEYSTORE="${KEYSTORE:-$HOME/workspace/tools/salira-bridge-debug.keystore}"
if [ ! -f "$KEYSTORE" ]; then
  "$JAVA_HOME/bin/keytool" -genkeypair -v \
    -keystore "$KEYSTORE" -alias androiddebugkey \
    -keyalg RSA -keysize 2048 -validity 10000 \
    -storepass android -keypass android \
    -dname "CN=Android Debug,O=Android,C=US"
fi
"$BUILD_TOOLS/zipalign" -f 4 "$BUILD_DIR/app-unaligned.apk" "$BUILD_DIR/app-aligned.apk"
"$BUILD_TOOLS/apksigner" sign \
  --ks "$KEYSTORE" --ks-pass pass:android --key-pass pass:android \
  --out "$OUT_DIR/app-debug.apk" "$BUILD_DIR/app-aligned.apk"

"$BUILD_TOOLS/apksigner" verify --verbose "$OUT_DIR/app-debug.apk"
"$BUILD_TOOLS/aapt2" dump badging "$OUT_DIR/app-debug.apk" | head -8
echo "APK: $OUT_DIR/app-debug.apk"
