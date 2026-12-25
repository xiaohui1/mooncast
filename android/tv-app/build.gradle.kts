import java.io.FileInputStream
import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

val versionFile = rootProject.file("../VERSION")
val appVersionName: String = if (versionFile.exists()) {
    versionFile.readText().trim().ifEmpty { "2.0.0" }
} else {
    "2.0.0"
}

val versionParts = appVersionName
    .substringBefore('-')
    .substringBefore('+')
    .split('.')
val versionMajor = versionParts.getOrNull(0)?.toIntOrNull() ?: 0
val versionMinor = versionParts.getOrNull(1)?.toIntOrNull() ?: 0
val versionPatch = versionParts.getOrNull(2)?.toIntOrNull() ?: 0
val appVersionCode = (versionMajor * 100_000 + versionMinor * 1_000 + versionPatch).coerceAtLeast(1)

val keystorePropsFile = rootProject.file("keystore.properties")
val keystoreProps = Properties().apply {
    if (keystorePropsFile.exists()) {
        FileInputStream(keystorePropsFile).use { load(it) }
    }
}

android {
    namespace = "com.mooncast.app"
    compileSdk = 36

    defaultConfig {
        applicationId = "com.mooncast.android.tv"
        // 低配包最低支持 Android 5.0；高配包在 flavor 中覆盖为 Android 8.0。
        minSdk = 21
        targetSdk = 35
        versionCode = appVersionCode
        versionName = appVersionName
        // TV 只需中英文资源，去掉依赖库的多余语言包，减小 APK 体积
        resConfigs("zh", "en")
        resValue("string", "app_name", "月映 TV")
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    flavorDimensions += "tier"
    productFlavors {
        /**
         * 低配包：Android 5.0+（API 21），只打 32 位 armeabi-v7a。
         * 不含 libmpv 及其 FFmpeg 动态库，播放走 ExoPlayer，APK 体积明显更小，
         * 适合老电视 / 老机顶盒。
         */
        create("low") {
            dimension = "tier"
            minSdk = 21
            versionNameSuffix = "-low"
            buildConfigField("boolean", "TV_HAS_MPV", "false")
            buildConfigField("String", "TV_UPDATE_CHANNEL", "\"tv_low\"")
            ndk {
                abiFilters.clear()
                abiFilters += "armeabi-v7a"
            }
        }
        /**
         * 高配包：Android 8.0+（API 26），只打 64 位 arm64-v8a。
         * 包含 MPV 内核及其 FFmpeg 动态库，体积相比三 ABI 通用包小很多。
         */
        create("high") {
            dimension = "tier"
            minSdk = 26
            versionNameSuffix = "-high"
            buildConfigField("boolean", "TV_HAS_MPV", "true")
            buildConfigField("String", "TV_UPDATE_CHANNEL", "\"tv_high\"")
            ndk {
                abiFilters.clear()
                abiFilters += "arm64-v8a"
            }
        }
    }

    // 低配包不带 MPV：从 low*RuntimeClasspath 中排除 libmpv AAR（约 25MB 未压缩 .so），
    // 播放器仍保留 ExoEngine + Media3 FFmpeg 解码器，低版本设备也无需加载 MPV。
    configurations.configureEach {
        if (name.startsWith("low") && name.endsWith("RuntimeClasspath")) {
            exclude(group = "dev.jdtech.mpv", module = "libmpv")
        }
    }

    signingConfigs {
        if (keystorePropsFile.exists()) {
            create("mooncast") {
                storeFile = rootProject.file(keystoreProps.getProperty("storeFile"))
                storePassword = keystoreProps.getProperty("storePassword")
                keyAlias = keystoreProps.getProperty("keyAlias")
                keyPassword = keystoreProps.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            // proguard-rules.pro 已保留 app / core / player 全部类，R8 主要压缩依赖库代码与资源
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
            if (keystorePropsFile.exists()) {
                signingConfig = signingConfigs.getByName("mooncast")
            }
        }
        debug {
            if (keystorePropsFile.exists()) {
                signingConfig = signingConfigs.getByName("mooncast")
            } else {
                applicationIdSuffix = ".debug"
                versionNameSuffix = "-debug"
            }
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        viewBinding = true
        buildConfig = true
    }

    packaging {
        resources {
            excludes += listOf(
                "/META-INF/{AL2.0,LGPL2.1}",
                "META-INF/DEPENDENCIES",
                "META-INF/LICENSE*"
            )
        }
        jniLibs {
            useLegacyPackaging = true
        }
    }

    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}

dependencies {
    implementation(project(":core"))
    implementation(project(":player"))
    implementation("androidx.leanback:leanback:1.0.0")
    implementation("androidx.core:core-ktx:1.15.0")
    implementation("androidx.appcompat:appcompat:1.7.0")
    implementation("com.google.android.material:material:1.12.0")
    implementation("androidx.activity:activity-ktx:1.9.3")
    implementation("androidx.fragment:fragment-ktx:1.8.5")
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.8.7")
    implementation("androidx.constraintlayout:constraintlayout:2.2.0")
    implementation("androidx.recyclerview:recyclerview:1.3.2")
    implementation("androidx.swiperefreshlayout:swiperefreshlayout:1.1.0")
    implementation("androidx.coordinatorlayout:coordinatorlayout:1.2.0")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("com.google.zxing:core:3.5.3")
    implementation("io.coil-kt:coil:2.7.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")
    // 全版本可用的汉字转拼音（不依赖 API 29+ 的 android.icu），TV 搜索首字母缩写必需
    implementation("com.belerweb:pinyin4j:2.5.1")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
    testImplementation("org.robolectric:robolectric:4.14.1")
}
