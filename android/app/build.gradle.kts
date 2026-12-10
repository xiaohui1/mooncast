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

val localProps = Properties().apply {
    val f = rootProject.file("local.properties")
    if (f.exists()) {
        FileInputStream(f).use { load(it) }
    }
}

fun secretField(name: String): String {
    val fromEnv = System.getenv(name)?.trim().orEmpty()
    if (fromEnv.isNotEmpty()) return fromEnv
    return localProps.getProperty(name, "")?.trim().orEmpty()
}

fun escapeBuildConfig(value: String): String =
    value.replace("\\", "\\\\").replace("\"", "\\\"")

val plaintextEndpointsUrl = "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/endpoints.json"
val defaultSubUrl = secretField("MOONCAST_DEFAULT_SUB_URL").trim().let { fromSecret ->
    when {
        fromSecret.isBlank() -> plaintextEndpointsUrl
        fromSecret.endsWith(".enc", ignoreCase = true) -> plaintextEndpointsUrl
        else -> fromSecret
    }
}
val defaultUpdateUrl = secretField("MOONCAST_UPDATE_URL").ifBlank {
    "https://gitee.com/yueguang145/mooncast-endpoints/raw/master/version.json"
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
        applicationId = "com.mooncast.android"
        minSdk = 26
        targetSdk = 35
        versionCode = appVersionCode
        versionName = appVersionName
        // TV 只需中英文资源，去掉依赖库的多余语言包，减小 APK 体积
        resConfigs("zh", "en")
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        ndk {
            abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64")
        }
        buildConfigField("String", "DEFAULT_SUB_URL", "\"${escapeBuildConfig(defaultSubUrl)}\"")
        buildConfigField("String", "DEFAULT_UPDATE_URL", "\"${escapeBuildConfig(defaultUpdateUrl)}\"")
    }

    flavorDimensions += "device"
    productFlavors {
        create("mobile") {
            dimension = "device"
            applicationIdSuffix = ".mobile"
            buildConfigField("boolean", "IS_TV", "false")
            resValue("string", "app_name", "月映")
        }
        create("tv") {
            dimension = "device"
            applicationIdSuffix = ".tv"
            buildConfigField("boolean", "IS_TV", "true")
            resValue("string", "app_name", "月映 TV")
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
            // proguard-rules.pro 已保留 app / player 全部类，R8 主要压缩依赖库代码与资源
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
    implementation(project(":player"))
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
    implementation("androidx.security:security-crypto:1.1.0-alpha06")
    implementation("com.google.zxing:core:3.5.3")
    implementation("io.coil-kt:coil:2.7.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")

    add("tvImplementation", "androidx.leanback:leanback:1.0.0")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
    testImplementation("org.robolectric:robolectric:4.14.1")
}
