package com.mooncast.app.tv

import org.junit.Assert.assertEquals
import org.junit.Test

class TvDisplayScaleTest {
    @Test
    fun narrowSmallestWidthGetsDensityCapped() {
        // 900px 短边、density=3.0 -> 300dp，小于 360dp，应压到 400dpi（360dp）
        assertEquals(400, TvDisplayScale.targetDensityDpi(900, 480, 3.0f, 1f))
    }

    @Test
    fun normalTvKeepsDensity() {
        // 1080px 短边、density=2.0 -> 540dp，保持不变
        assertEquals(320, TvDisplayScale.targetDensityDpi(1080, 320, 2.0f, 1f))
    }
}
