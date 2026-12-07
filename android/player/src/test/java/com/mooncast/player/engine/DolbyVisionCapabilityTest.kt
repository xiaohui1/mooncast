package com.mooncast.player.engine

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DolbyVisionCapabilityTest {

    @Test
    fun hits_known_dv_filenames() {
        assertTrue(DolbyVisionCapability.looksLikeDolbyVision("4KHQ_DV_DTS&DDP&国粤双语-GyWEB.mp4", ""))
        assertTrue(DolbyVisionCapability.looksLikeDolbyVision("movie.DoVi.mkv", ""))
        assertTrue(DolbyVisionCapability.looksLikeDolbyVision("show.Dolby.Vision.mp4", ""))
    }

    @Test
    fun misses_hdr_only() {
        assertFalse(DolbyVisionCapability.looksLikeDolbyVision("4KHQHDR10_2160p.mkv", ""))
        assertFalse(DolbyVisionCapability.looksLikeDolbyVision("普通1080p.mp4", "每日新闻"))
    }
}