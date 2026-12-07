package com.mooncast.player.track

import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class TrackFormatterTest {

    @Test
    fun formatAudioTrack_keepsMeaningfulContainerLabel() {
        val label = TrackFormatter.formatAudioTrack(
            rawLabel = "DTS5.1 国语 [Gyweb]",
            language = "chi",
            mimeType = "audio/vnd.dts",
            channels = 6,
            bitrateBps = 1_509_500
        )
        assertEquals("DTS5.1 国语 [Gyweb]", label)
    }

    @Test
    fun formatAudioTrack_composesChineseBadgeWhenLabelIsIsoCode() {
        val label = TrackFormatter.formatAudioTrack(
            rawLabel = "chi",
            language = "yue",
            mimeType = "audio/eac3",
            channels = 6,
            bitrateBps = 448_000
        )
        assertEquals("粤语 · DDP · 5.1 · 448K", label)
    }

    @Test
    fun formatAudioTrack_trueHdBadge() {
        val label = TrackFormatter.formatAudioTrack(
            rawLabel = "",
            language = "eng",
            mimeType = "audio/true-hd",
            channels = 8,
            bitrateBps = 0
        )
        assertTrue(label.contains("TrueHD"))
        assertTrue(label.contains("英语"))
        assertTrue(label.contains("7.1"))
    }

    @Test
    fun formatAudioTrack_dtsHdBadge() {
        val fromMime = TrackFormatter.formatAudioTrack(
            rawLabel = "",
            language = "chi",
            mimeType = "audio/vnd.dts.hd",
            channels = 6,
            bitrateBps = 0
        )
        assertTrue(fromMime.contains("DTS-HD"))
        val fromCodec = TrackFormatter.codecBadge("audio/vnd.dts", "dts-hd")
        assertEquals("DTS-HD", fromCodec)
    }

    @Test
    fun extractPreferenceKeyword_yueyu() {
        assertEquals("粤语", TrackFormatter.extractPreferenceKeyword("DTS5.1 粤语 [Gyweb]"))
        assertEquals("国语", TrackFormatter.extractPreferenceKeyword("DDP5.1 448K 国语 [Gyweb]"))
    }

    @Test
    fun findPreferred_returnsYueyuIndex() {
        val tracks = listOf(
            audio("a0", "DTS5.1 国语 [Gyweb]", "chi"),
            audio("a1", "DTS5.1 粤语 [Gyweb]", "yue"),
            audio("a2", "AAC 2.0 英语", "eng")
        )
        assertEquals("粤语", TrackFormatter.extractPreferenceKeyword(tracks[1].displayName))
        assertEquals(1, TrackFormatter.findPreferred(tracks, "粤语"))
        assertEquals(0, TrackFormatter.findPreferred(tracks, "国语"))
    }

    @Test
    fun withUnsupportedHint_appendsNeedMpv() {
        val name = TrackFormatter.formatAudioTrack(
            rawLabel = "DTS5.1 国语 [Gyweb]",
            language = "chi",
            supported = false
        )
        assertTrue(name.endsWith(TrackFormatter.UNSUPPORTED_HINT))
        assertTrue(name.startsWith("DTS5.1 国语 [Gyweb]"))
    }

    private fun audio(id: String, display: String, language: String): TrackItem {
        return TrackItem(
            id = id,
            kind = TrackKind.AUDIO,
            groupIndex = 0,
            trackIndex = 0,
            displayName = display,
            rawLabel = display,
            language = language
        )
    }
}
