package com.mooncast.player.track

import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import java.util.Locale

/**
 * 音轨 / 视轨 / 字幕展示名。
 *
 * 对标 FongMi TrackUtil + 月映实测《空枪》多音轨：
 * 1. 容器 `format.label` 有意义时原样展示（如 `DTS5.1 国语 [Gyweb]`），彻底打败夸克官方只显示 `chi`；
 * 2. 否则拼接 `语言中文名 · 编解码徽章 · 声道 · 码率`；
 * 3. 不支持的轨由调用方再追加「需切 MPV」，本对象不吞轨。
 */
object TrackFormatter {

    const val UNSUPPORTED_HINT = "需切 MPV"

    private val ISO_CODE = Regex("^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]+)*$")
    private val PREFERENCE_KEYWORDS = listOf(
        "粤语", "粤配", "国语", "普通话", "台配", "中文",
        "英语", "日语", "韩语", "法语", "德语", "俄语", "泰语", "越南语", "西班牙语"
    )

    private val LANGUAGE_NAMES = mapOf(
        "chi" to "国语",
        "zho" to "国语",
        "zh" to "国语",
        "cmn" to "国语",
        "zh-cn" to "国语",
        "zh-hans" to "国语",
        "zh-sg" to "国语",
        "yue" to "粤语",
        "zh-yue" to "粤语",
        "yue-hk" to "粤语",
        "zh-hk" to "粤语",
        "zh-tw" to "国语",
        "zh-hant" to "国语",
        "eng" to "英语",
        "en" to "英语",
        "jpn" to "日语",
        "ja" to "日语",
        "kor" to "韩语",
        "ko" to "韩语",
        "fra" to "法语",
        "fre" to "法语",
        "fr" to "法语",
        "deu" to "德语",
        "ger" to "德语",
        "de" to "德语",
        "spa" to "西班牙语",
        "es" to "西班牙语",
        "rus" to "俄语",
        "ru" to "俄语",
        "tha" to "泰语",
        "th" to "泰语",
        "vie" to "越南语",
        "vi" to "越南语",
        "ita" to "意大利语",
        "it" to "意大利语",
        "por" to "葡萄牙语",
        "pt" to "葡萄牙语",
        "ara" to "阿拉伯语",
        "ar" to "阿拉伯语",
        "hin" to "印地语",
        "hi" to "印地语",
        "und" to "",
        "null" to ""
    )

    fun formatAudioTrack(
        rawLabel: String,
        language: String,
        mimeType: String = "",
        channels: Int = 0,
        bitrateBps: Int = 0,
        codec: String = "",
        supported: Boolean = true
    ): String {
        val name = if (isMeaningfulLabel(rawLabel, language)) {
            rawLabel.trim()
        } else {
            joinParts(
                languageDisplayName(language),
                codecBadge(mimeType, codec),
                channelLayout(channels),
                bitrateLabel(bitrateBps)
            ).ifBlank { "音轨" }
        }
        return if (supported) name else withUnsupportedHint(name)
    }

    fun formatVideoTrack(
        rawLabel: String,
        width: Int = 0,
        height: Int = 0,
        mimeType: String = "",
        codec: String = "",
        supported: Boolean = true
    ): String {
        val name = if (isMeaningfulLabel(rawLabel, "")) {
            rawLabel.trim()
        } else {
            val resolution = if (width > 0 && height > 0) "${width}×${height}" else ""
            joinParts(resolution, videoCodecBadge(mimeType, codec)).ifBlank { "视轨" }
        }
        return if (supported) name else withUnsupportedHint(name)
    }

    fun formatTextTrack(
        rawLabel: String,
        language: String,
        mimeType: String = "",
        index: Int = 0,
        supported: Boolean = true
    ): String {
        val name = when {
            isMeaningfulLabel(rawLabel, language) -> rawLabel.trim()
            languageDisplayName(language).isNotBlank() -> languageDisplayName(language)
            else -> "字幕 ${index + 1}"
        }
        val withMime = if (mimeType.contains("ass", ignoreCase = true) || mimeType.contains("ssa", ignoreCase = true)) {
            if (name.contains("ASS", ignoreCase = true)) name else "$name · ASS"
        } else {
            name
        }
        return if (supported) withMime else withUnsupportedHint(withMime)
    }

    fun withUnsupportedHint(displayName: String): String {
        val trimmed = displayName.trim()
        if (trimmed.contains(UNSUPPORTED_HINT)) return trimmed
        return "$trimmed $UNSUPPORTED_HINT"
    }

    fun isMeaningfulLabel(label: String?, language: String = ""): Boolean {
        val text = label?.trim().orEmpty()
        if (text.isEmpty()) return false
        if (language.isNotBlank() && text.equals(language, ignoreCase = true)) return false
        if (ISO_CODE.matches(text) && LANGUAGE_NAMES.containsKey(text.lowercase(Locale.ROOT))) return false
        if (ISO_CODE.matches(text) && text.length <= 3) return false
        return true
    }

    fun languageDisplayName(language: String): String {
        if (language.isBlank()) return ""
        val key = language.trim().replace('_', '-').lowercase(Locale.ROOT)
        LANGUAGE_NAMES[key]?.let { return it }
        val primary = key.substringBefore('-')
        LANGUAGE_NAMES[primary]?.let { return it }
        return language.trim()
    }

    fun codecBadge(mimeType: String, codec: String = ""): String {
        val blob = "$mimeType $codec".lowercase(Locale.ROOT)
        if (blob.isBlank()) return ""
        return when {
            "atmos" in blob -> "Atmos"
            "truehd" in blob || "true-hd" in blob || blob.contains("mlp") -> "TrueHD"
            "dts-hd" in blob || "dtshd" in blob || "dca-hd" in blob || "vnd.dts.hd" in blob -> "DTS-HD"
            "dts" in blob || "dca" in blob || "vnd.dts" in blob -> "DTS"
            "eac3" in blob || "e-ac-3" in blob || "ec-3" in blob || "ddp" in blob -> "DDP"
            "ac3" in blob || "ac-3" in blob -> "AC3"
            "flac" in blob -> "FLAC"
            "opus" in blob -> "Opus"
            "vorbis" in blob -> "Vorbis"
            "aac" in blob || "mp4a" in blob -> "AAC"
            "mp3" in blob || "mpeg" in blob && "video" !in blob -> "MP3"
            "pcm" in blob -> "PCM"
            else -> {
                val fromCodec = codec.substringBefore('.').substringBefore(' ').trim()
                fromCodec.uppercase(Locale.ROOT).takeIf { it.isNotBlank() && it.length <= 12 }.orEmpty()
            }
        }
    }

    fun videoCodecBadge(mimeType: String, codec: String = ""): String {
        val blob = "$mimeType $codec".lowercase(Locale.ROOT)
        return when {
            "hevc" in blob || "hvc1" in blob || "hev1" in blob || "h265" in blob -> "HEVC"
            "avc" in blob || "h264" in blob || "avc1" in blob -> "H.264"
            "av1" in blob || "av01" in blob -> "AV1"
            "vp9" in blob -> "VP9"
            "vp8" in blob -> "VP8"
            "mpeg2" in blob -> "MPEG-2"
            else -> codecBadge(mimeType, codec)
        }
    }

    fun channelLayout(channels: Int): String {
        if (channels <= 0) return ""
        return when (channels) {
            1 -> "1.0"
            2 -> "2.0"
            3 -> "2.1"
            4 -> "4.0"
            5 -> "5.0"
            6 -> "5.1"
            7 -> "6.1"
            8 -> "7.1"
            10 -> "7.1.2"
            else -> "${channels}ch"
        }
    }

    fun bitrateLabel(bitrateBps: Int): String {
        if (bitrateBps <= 0) return ""
        return if (bitrateBps >= 1_000_000) {
            val mb = bitrateBps / 1_000_000.0
            if (mb >= 10) "${mb.toInt()}M" else String.format(Locale.US, "%.1fM", mb)
        } else {
            "${(bitrateBps + 500) / 1000}K"
        }
    }

    /**
     * 从展示名里抽出可记忆的偏好关键词（粤语 / 国语 / 英语 …），
     * 供续集自动优先选轨。
     */
    fun extractPreferenceKeyword(label: String): String? {
        if (label.isBlank()) return null
        return PREFERENCE_KEYWORDS.firstOrNull { label.contains(it) }
    }

    /**
     * 在音轨列表中按偏好关键词找下标；找不到返回 -1。
     */
    fun findPreferred(tracks: List<TrackItem>, keyword: String): Int {
        if (keyword.isBlank()) return -1
        val audio = tracks.withIndex().filter { it.value.kind == TrackKind.AUDIO }
        audio.firstOrNull { candidate ->
            val item = candidate.value
            item.displayName.contains(keyword) ||
                item.rawLabel.contains(keyword) ||
                extractPreferenceKeyword(item.displayName) == keyword ||
                extractPreferenceKeyword(item.rawLabel) == keyword
        }?.let { return it.index }
        // 语言码兜底：粤语 ↔ yue
        val langHint = when (keyword) {
            "粤语", "粤配" -> listOf("yue", "zh-yue", "zh-hk")
            "国语", "普通话" -> listOf("chi", "zho", "zh", "cmn")
            "英语" -> listOf("eng", "en")
            "日语" -> listOf("jpn", "ja")
            "韩语" -> listOf("kor", "ko")
            else -> emptyList()
        }
        if (langHint.isNotEmpty()) {
            audio.firstOrNull { idx ->
                langHint.any { idx.value.language.equals(it, ignoreCase = true) }
            }?.let { return it.index }
        }
        return -1
    }

    fun subtitleMimeFromPath(path: String): String {
        val lower = path.lowercase(Locale.ROOT)
        return when {
            lower.endsWith(".vtt") -> "text/vtt"
            lower.endsWith(".ssa") || lower.endsWith(".ass") -> "text/x-ssa"
            lower.endsWith(".ttml") || lower.endsWith(".xml") || lower.endsWith(".dfxp") -> "application/ttml+xml"
            else -> "application/x-subrip"
        }
    }

    private fun joinParts(vararg parts: String): String {
        return parts.filter { it.isNotBlank() }.joinToString(" · ")
    }
}
