package com.mooncast.player.engine

import android.content.Context
import android.content.pm.PackageManager
import android.media.MediaCodecList
import android.os.Build
import android.view.Display
import android.hardware.display.DisplayManager

enum class DolbyVisionPolicy {
    AUTO,
    COMPAT_MPV,
    NATIVE_EXO;

    companion object {
        fun fromStored(raw: String?): DolbyVisionPolicy =
            entries.firstOrNull { it.name.equals(raw?.trim(), ignoreCase = true) } ?: AUTO
    }
}

data class DeviceVideoCapabilities(
    val displaySupportsDolbyVision: Boolean,
    val hasHardwareDvDecoder: Boolean,
    val supportsVulkan11: Boolean
) {
    val supportsTrueDolbyVision: Boolean
        get() = displaySupportsDolbyVision && hasHardwareDvDecoder
}

object DolbyVisionCapability {
    private val dvPattern = Regex(
        """(?i)(^|[._\-\s\[\(])(dv|dovi|dolby[._\-\s]?vision)([._\-\s\]\)]|$)"""
    )

    fun looksLikeDolbyVision(fileName: String, title: String = ""): Boolean {
        val src = "$fileName $title"
        return dvPattern.containsMatchIn(src)
    }

    fun detect(context: Context): DeviceVideoCapabilities {
        val app = context.applicationContext
        val displayDv = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            val dm = app.getSystemService(Context.DISPLAY_SERVICE) as? DisplayManager
            val display: Display? = dm?.getDisplay(Display.DEFAULT_DISPLAY)
            val types = display?.hdrCapabilities?.supportedHdrTypes ?: intArrayOf()
            types.any { it == Display.HdrCapabilities.HDR_TYPE_DOLBY_VISION }
        } else {
            false
        }
        val hwDv = hasHardwareDvDecoder()
        val vulkan = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            app.packageManager.hasSystemFeature(
                PackageManager.FEATURE_VULKAN_HARDWARE_VERSION,
                0x00401000
            )
        } else {
            false
        }
        return DeviceVideoCapabilities(displayDv, hwDv, vulkan)
    }

    private fun hasHardwareDvDecoder(): Boolean {
        return try {
            val list = MediaCodecList(MediaCodecList.ALL_CODECS)
            list.codecInfos.any { info ->
                if (info.isEncoder) return@any false
                if (!info.supportedTypes.any { it.equals("video/dolby-vision", ignoreCase = true) }) {
                    return@any false
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    info.isHardwareAccelerated && !info.isSoftwareOnly
                } else {
                    val name = info.name.lowercase()
                    !name.startsWith("omx.google.") && !name.startsWith("c2.android.")
                }
            }
        } catch (_: Throwable) {
            false
        }
    }
}