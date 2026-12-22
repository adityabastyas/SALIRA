// BuildConfig untuk jalur build MANUAL (kotlinc + aapt2 + d8, tanpa
// Gradle). File ini TIDAK dipakai oleh build Gradle: AGP menghasilkan
// BuildConfig-nya sendiri, dan file ini sengaja tinggal di luar
// src/main supaya tidak bentrok (duplicate class) dengan yang
// dihasilkan AGP. Jangan pindahkan file ini ke src/main.
package id.salira.bridge;

public final class BuildConfig {
    public static final boolean DEBUG = true;
    public static final String APPLICATION_ID = "id.salira.bridge";
    public static final String BUILD_TYPE = "debug";
    public static final int VERSION_CODE = 11;
    public static final String VERSION_NAME = "1.1.0";
}
