package com.mooncast.app.update

data class AppUpdateInfo(
    val versionCode: Int,
    val versionName: String,
    val force: Boolean,
    val changelog: String,
    val apkUrl: String,
    val fallbackUrls: List<String>,
    val sha256: String,
    val sizeBytes: Long
)

sealed class UpdateCheckResult {
    data class Available(val info: AppUpdateInfo) : UpdateCheckResult()
    data class UpToDate(
        val currentVersionName: String,
        val currentVersionCode: Int,
        val note: String? = null
    ) : UpdateCheckResult()
    data class Failed(val message: String) : UpdateCheckResult()
}

data class DownloadProgress(
    val downloadedBytes: Long,
    val totalBytes: Long,
    val speedBytesPerSec: Long
)