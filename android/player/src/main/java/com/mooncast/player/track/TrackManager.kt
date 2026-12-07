/*
 * Copyright (C) 2024 FongMi
 * SPDX-License-Identifier: GPL-3.0-only
 *
 * Adapted from FongMi/TV TrackUtil.java (https://github.com/FongMi/TV)
 * and takagen99/Box EXOmPlayer.java (AGPL-3.0, https://github.com/takagen99/Box)
 * for MoonCast. Modifications © MoonCast.
 */
package com.mooncast.player.track

import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MimeTypes
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.Tracks
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import dev.jdtech.mpv.MPVLib
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

/**
 * 多音轨 / 视轨 / 字幕枚举与切换。
 *
 * 铁律：禁止 `if (!group.isTrackSupported(i)) continue`。
 * 不支持的轨照样列出，[TrackItem.supported] = false，展示名追加「需切 MPV」。
 */
@UnstableApi
class TrackManager {

    /** mediaKey → 记忆的音轨偏好关键词（粤语 / 国语 …） */
    private val preferredKeywords = ConcurrentHashMap<String, String>()

    var mediaKey: String = ""

    fun rememberPreference(track: TrackItem) {
        if (track.kind != TrackKind.AUDIO) return
        val keyword = TrackFormatter.extractPreferenceKeyword(track.displayName)
            ?: TrackFormatter.extractPreferenceKeyword(track.rawLabel)
            ?: TrackFormatter.languageDisplayName(track.language).ifBlank { null }
            ?: return
        if (mediaKey.isNotBlank()) {
            preferredKeywords[mediaKey] = keyword
        }
        preferredKeywords[GLOBAL_KEY] = keyword
    }

    fun preferredKeyword(): String {
        if (mediaKey.isNotBlank()) {
            preferredKeywords[mediaKey]?.let { return it }
        }
        return preferredKeywords[GLOBAL_KEY].orEmpty()
    }

    fun findPreferred(tracks: List<TrackItem>): TrackItem? {
        val index = TrackFormatter.findPreferred(tracks, preferredKeyword())
        return tracks.getOrNull(index)
    }

    fun collectFromExo(player: ExoPlayer): List<TrackItem> {
        return collectFromTracks(player.currentTracks)
    }

    fun collectFromTracks(tracks: Tracks): List<TrackItem> {
        val result = ArrayList<TrackItem>()
        tracks.groups.forEachIndexed { groupIndex, group ->
            val kind = kindOf(group.type) ?: return@forEachIndexed
            for (trackIndex in 0 until group.length) {
                val format = group.getTrackFormat(trackIndex)
                val supported = group.isTrackSupported(trackIndex)
                val selected = group.isSelected && group.isTrackSelected(trackIndex)
                val isExternalSubtitle = kind == TrackKind.TEXT && isExoExternalSubtitle(format)
                result += toTrackItem(
                    format = format,
                    kind = kind,
                    groupIndex = groupIndex,
                    trackIndex = trackIndex,
                    selected = selected,
                    supported = supported,
                    ordinal = result.count { it.kind == kind },
                    isExternalSubtitle = isExternalSubtitle
                )
            }
        }
        return result
    }

    fun selectOnExo(player: ExoPlayer, track: TrackItem): Boolean {
        val groups = player.currentTracks.groups
        if (track.groupIndex !in groups.indices) return false
        val group = groups[track.groupIndex]
        if (track.trackIndex !in 0 until group.length) return false
        val override = TrackSelectionOverride(group.mediaTrackGroup, track.trackIndex)
        player.trackSelectionParameters = player.trackSelectionParameters
            .buildUpon()
            .setTrackTypeDisabled(typeOf(track.kind), false)
            .setOverrideForType(override)
            .build()
        rememberPreference(track)
        return true
    }

    fun disableTextOnExo(player: ExoPlayer) {
        player.trackSelectionParameters = player.trackSelectionParameters
            .buildUpon()
            .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true)
            .clearOverridesOfType(C.TRACK_TYPE_TEXT)
            .build()
    }

    fun restoreSelected(player: ExoPlayer, selected: List<TrackItem>) {
        selected.forEach { item ->
            val current = collectFromExo(player)
            val match = current.firstOrNull { candidate ->
                candidate.kind == item.kind && (
                    (item.id.isNotBlank() && candidate.id == item.id) ||
                        (candidate.groupIndex == item.groupIndex && candidate.trackIndex == item.trackIndex) ||
                        (item.rawLabel.isNotBlank() && candidate.rawLabel == item.rawLabel) ||
                        (item.language.isNotBlank() && candidate.language == item.language && candidate.codec == item.codec)
                    )
            } ?: current.firstOrNull { it.kind == item.kind && it.displayName == item.displayName }
            if (match != null) selectOnExo(player, match)
        }
    }

    fun collectFromMpv(mpv: MPVLib): List<TrackItem> {
        val count = mpv.getPropertyInt("track-list/count") ?: 0
        val result = ArrayList<TrackItem>(count)
        var audioOrdinal = 0
        var videoOrdinal = 0
        var textOrdinal = 0
        for (i in 0 until count) {
            val type = mpv.getPropertyString("track-list/$i/type").orEmpty()
            val kind = when (type) {
                "audio" -> TrackKind.AUDIO
                "video" -> TrackKind.VIDEO
                "sub" -> TrackKind.TEXT
                else -> continue
            }
            val id = (mpv.getPropertyInt("track-list/$i/id") ?: i).toString()
            val title = mpv.getPropertyString("track-list/$i/title").orEmpty()
            val lang = mpv.getPropertyString("track-list/$i/lang").orEmpty()
            val codec = mpv.getPropertyString("track-list/$i/codec").orEmpty()
            val selected = mpv.getPropertyBoolean("track-list/$i/selected") == true
            val channels = mpv.getPropertyInt("track-list/$i/demux-channel-count")
                ?: parseChannelLayout(mpv.getPropertyString("track-list/$i/demux-channels"))
            val bitrate = mpv.getPropertyInt("track-list/$i/demux-bitrate") ?: 0
            val width = mpv.getPropertyInt("track-list/$i/demux-w") ?: 0
            val height = mpv.getPropertyInt("track-list/$i/demux-h") ?: 0
            val ordinal = when (kind) {
                TrackKind.AUDIO -> audioOrdinal++
                TrackKind.VIDEO -> videoOrdinal++
                TrackKind.TEXT -> textOrdinal++
            }
            val displayName = when (kind) {
                TrackKind.AUDIO -> TrackFormatter.formatAudioTrack(
                    rawLabel = title,
                    language = lang,
                    mimeType = "",
                    channels = channels,
                    bitrateBps = bitrate,
                    codec = codec
                )
                TrackKind.VIDEO -> TrackFormatter.formatVideoTrack(
                    rawLabel = title,
                    width = width,
                    height = height,
                    codec = codec
                )
                TrackKind.TEXT -> {
                    val base = TrackFormatter.formatTextTrack(
                        rawLabel = title,
                        language = lang,
                        index = ordinal
                    )
                    val isExternal = mpv.getPropertyBoolean("track-list/$i/external") == true
                    appendSubtitleSourceSuffix(base, isExternal)
                }
            }
            result += TrackItem(
                id = id,
                kind = kind,
                groupIndex = 0,
                trackIndex = i,
                displayName = displayName,
                rawLabel = title,
                language = lang,
                codec = codec,
                channels = channels,
                bitrateBps = bitrate,
                selected = selected,
                supported = true
            )
        }
        return result
    }

    fun selectOnMpv(mpv: MPVLib, track: TrackItem): Boolean {
        if (track.kind == TrackKind.TEXT && track.id == OFF_TRACK_ID) {
            disableTextOnMpv(mpv)
            return true
        }
        val property = when (track.kind) {
            TrackKind.AUDIO -> "aid"
            TrackKind.VIDEO -> "vid"
            TrackKind.TEXT -> "sid"
        }
        val id = track.id.ifBlank { (track.trackIndex + 1).toString() }
        mpv.setPropertyString(property, id)
        rememberPreference(track)
        return true
    }

    fun disableTextOnMpv(mpv: MPVLib) {
        mpv.setPropertyString("sid", "no")
    }

    private fun toTrackItem(
        format: Format,
        kind: TrackKind,
        groupIndex: Int,
        trackIndex: Int,
        selected: Boolean,
        supported: Boolean,
        ordinal: Int,
        isExternalSubtitle: Boolean = false
    ): TrackItem {
        val rawLabel = format.label.orEmpty()
        val language = format.language.orEmpty()
        val codec = format.codecs.orEmpty()
        val mime = format.sampleMimeType.orEmpty()
        val channels = format.channelCount.takeIf { it != Format.NO_VALUE } ?: 0
        val bitrate = format.bitrate.takeIf { it != Format.NO_VALUE } ?: 0
        val displayName = when (kind) {
            TrackKind.AUDIO -> TrackFormatter.formatAudioTrack(
                rawLabel = rawLabel,
                language = language,
                mimeType = mime,
                channels = channels,
                bitrateBps = bitrate,
                codec = codec,
                supported = supported
            )
            TrackKind.VIDEO -> TrackFormatter.formatVideoTrack(
                rawLabel = rawLabel,
                width = format.width.takeIf { it != Format.NO_VALUE } ?: 0,
                height = format.height.takeIf { it != Format.NO_VALUE } ?: 0,
                mimeType = mime,
                codec = codec,
                supported = supported
            )
            TrackKind.TEXT -> {
                val base = TrackFormatter.formatTextTrack(
                    rawLabel = rawLabel,
                    language = language,
                    mimeType = mime,
                    index = ordinal,
                    supported = supported
                )
                appendSubtitleSourceSuffix(base, isExternalSubtitle)
            }
        }
        val id = format.id ?: "${kind.name.lowercase(Locale.ROOT)}-$groupIndex-$trackIndex"
        return TrackItem(
            id = id,
            kind = kind,
            groupIndex = groupIndex,
            trackIndex = trackIndex,
            displayName = displayName,
            rawLabel = rawLabel,
            language = language,
            codec = codec.ifBlank { mime },
            channels = channels,
            bitrateBps = bitrate,
            selected = selected,
            supported = supported
        )
    }

    private fun isExoExternalSubtitle(format: Format): Boolean {
        return format.id?.startsWith("ext") == true ||
            (format.selectionFlags and C.SELECTION_FLAG_DEFAULT == 0 &&
                format.label?.contains("外挂") == true) ||
            (format.roleFlags and C.ROLE_FLAG_ALTERNATE != 0)
    }

    private fun appendSubtitleSourceSuffix(displayName: String, isExternal: Boolean): String {
        if (displayName.contains("[外挂]") || displayName.contains("[内嵌]")) {
            return displayName
        }
        return displayName + if (isExternal) " [外挂]" else " [内嵌]"
    }

    private fun kindOf(type: Int): TrackKind? = when (type) {
        C.TRACK_TYPE_AUDIO -> TrackKind.AUDIO
        C.TRACK_TYPE_VIDEO -> TrackKind.VIDEO
        C.TRACK_TYPE_TEXT -> TrackKind.TEXT
        else -> null
    }

    private fun typeOf(kind: TrackKind): Int = when (kind) {
        TrackKind.AUDIO -> C.TRACK_TYPE_AUDIO
        TrackKind.VIDEO -> C.TRACK_TYPE_VIDEO
        TrackKind.TEXT -> C.TRACK_TYPE_TEXT
    }

    private fun parseChannelLayout(layout: String?): Int {
        if (layout.isNullOrBlank()) return 0
        // mpv demux-channels 形如 "5.1" / "7.1(wide)" / "stereo"
        val lower = layout.lowercase(Locale.ROOT)
        return when {
            "7.1" in lower -> 8
            "5.1" in lower -> 6
            "2.1" in lower -> 3
            "stereo" in lower || "2.0" in lower -> 2
            "mono" in lower -> 1
            else -> Regex("""(\d+)""").find(lower)?.groupValues?.getOrNull(1)?.toIntOrNull() ?: 0
        }
    }

    companion object {
        private const val GLOBAL_KEY = "__global__"

        const val OFF_TRACK_ID = "off"

        fun offSubtitleTrack(selected: Boolean): TrackItem = TrackItem(
            id = OFF_TRACK_ID,
            kind = TrackKind.TEXT,
            groupIndex = -1,
            trackIndex = -1,
            displayName = "关闭字幕",
            rawLabel = "",
            language = "",
            codec = "",
            channels = 0,
            bitrateBps = 0,
            selected = selected,
            supported = true
        )

        fun mimeIsAudio(mime: String?): Boolean = mime != null && MimeTypes.isAudio(mime)
        fun mimeIsVideo(mime: String?): Boolean = mime != null && MimeTypes.isVideo(mime)
        fun mimeIsText(mime: String?): Boolean = mime != null && MimeTypes.isText(mime)
    }
}
