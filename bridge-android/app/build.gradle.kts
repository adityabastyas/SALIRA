plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "id.salira.bridge"
    compileSdk = 34

    defaultConfig {
        applicationId = "id.salira.bridge"
        minSdk = 26
        targetSdk = 34
        versionCode = 12
        versionName = "1.2.0"
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }

    // BuildConfig (VERSION_NAME dll.) dipakai MainActivity dan
    // BridgeHttpServer; AGP 8 mematikannya secara default.
    buildFeatures {
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }
}

// Sengaja tanpa dependensi eksternal: HTTP server memakai ServerSocket
// stdlib, JSON memakai org.json bawaan Android, USB memakai UsbManager
// bawaan. Ini menjaga build tetap bisa diulang tanpa repositori
// pihak ketiga di luar plugin Android/Kotlin.
dependencies {
}
