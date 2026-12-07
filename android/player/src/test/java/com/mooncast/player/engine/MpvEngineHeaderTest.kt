package com.mooncast.player.engine

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MpvEngineHeaderTest {

    @Test
    fun splitMpvHeaders_userAgentWithCommaGoesToFirst_restJoinedByComma() {
        val headers = mapOf(
            "User-Agent" to "Mozilla/5.0, Chrome/120",
            "Authorization" to "Bearer abc123",
            "Referer" to "https://example.com/path"
        )
        val (ua, fields) = splitMpvHeaders(headers)

        assertEquals("Mozilla/5.0, Chrome/120", ua)
        assertFalse(fields.contains("\r"))
        assertFalse(fields.contains("\n"))
        assertFalse(fields.contains("User-Agent", ignoreCase = true))
        assertTrue(fields.contains("Authorization: Bearer abc123"))
        assertTrue(fields.contains("Referer: https://example.com/path"))
        assertTrue(fields.contains(","))
    }

    @Test
    fun splitMpvHeaders_filtersCommaValuesInNonUserAgentHeaders() {
        val headers = mapOf(
            "Accept" to "text/html, application/json",
            "X-Token" to "ok"
        )
        val (ua, fields) = splitMpvHeaders(headers)

        assertNull(ua)
        assertFalse(fields.contains("Accept"))
        assertEquals("X-Token: ok", fields)
    }

    @Test
    fun splitMpvHeaders_caseInsensitiveUserAgentKey() {
        val headers = mapOf(
            "user-agent" to "  MoonCast/1.0  ",
            "Cookie" to "a=1"
        )
        val (ua, fields) = splitMpvHeaders(headers)

        assertEquals("MoonCast/1.0", ua)
        assertEquals("Cookie: a=1", fields)
    }

    @Test
    fun isTranscodeStream_hlsUrl_returnsTrue() {
        assertTrue(isTranscodeStream("https://cdn.example.com/live/playlist.m3u8", ""))
        assertTrue(isTranscodeStream("https://cdn.example.com/stream/m3u8/index", ""))
    }

    @Test
    fun isTranscodeStream_cloudTranscodeKeyword_returnsTrue() {
        assertTrue(isTranscodeStream("https://cdn.example.com/file.mkv", "1080P 高清"))
        assertTrue(isTranscodeStream("https://cdn.example.com/file.mkv", "云端转码"))
        assertTrue(isTranscodeStream("https://cdn.example.com/file.mkv", "流畅"))
    }

    @Test
    fun isTranscodeStream_originalQuality_returnsFalse() {
        assertFalse(isTranscodeStream("https://cdn.example.com/file.mkv", "原画 302 直连"))
        assertFalse(isTranscodeStream("https://cdn.example.com/direct.mp4", "原画"))
    }
}
