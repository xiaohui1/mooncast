import java.io.FileInputStream
import java.util.Properties

plugins {
    id("com.android.library")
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

android {
    namespace = "com.mooncast.core"
    compileSdk = 36

    defaultConfig {
        minSdk = 26
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        consumerProguardFiles("consumer-rules.pro")
        buildConfigField("String", "DEFAULT_SUB_URL", "\"${escapeBuildConfig(defaultSubUrl)}\"")
        buildConfigField("String", "DEFAULT_UPDATE_URL", "\"${escapeBuildConfig(defaultUpdateUrl)}\"")
        buildConfigField("String", "VERSION_NAME", "\"${escapeBuildConfig(appVersionName)}\"")
        buildConfigField("int", "VERSION_CODE", "$appVersionCode")
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    buildFeatures {
        buildConfig = true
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
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.8.7")
    implementation("androidx.recyclerview:recyclerview:1.3.2")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("androidx.security:security-crypto:1.1.0-alpha06")
    implementation("com.google.zxing:core:3.5.3")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.9.0")

    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
    testImplementation("org.robolectric:robolectric:4.14.1")
}
