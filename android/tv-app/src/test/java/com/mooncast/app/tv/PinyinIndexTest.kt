package com.mooncast.app.tv

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class PinyinIndexTest {

    @Test
    fun fullPinyinAndInitials() {
        assertEquals("duoxiyijiaren", PinyinIndex.fullPinyin("多喜一家人"))
        assertEquals("dxyjr", PinyinIndex.initials("多喜一家人"))
        assertEquals("xxnll", PinyinIndex.initials("谢谢你来了"))
        assertEquals("sgyy", PinyinIndex.initials("三国演义"))
        assertEquals("ddlxj", PinyinIndex.initials("丁丁历险记"))
    }

    @Test
    fun initialsMatchScoreWorksWithoutAndroidIcu() {
        assertTrue(PinyinIndex.matchScore("多喜一家人", "dxyjr") >= 88)
        assertTrue(PinyinIndex.matchScore("谢谢你来了", "xxnll") >= 88)
        assertTrue(PinyinIndex.matchScore("三国演义", "sgyy") >= 88)
        assertTrue(PinyinIndex.matchScore("丁丁历险记", "ddlxj") >= 88)
        assertTrue(PinyinIndex.matchScore("多喜一家人", "dx") >= 88)
        assertTrue(PinyinIndex.matchScore("多喜一家人", "duoxi") >= 62)
    }

    @Test
    fun polyphonicTitleMatchesMultipleReadings() {
        // 重：zhong / chong；长：zhang / chang；多音字任意常见读音都要能命中
        assertTrue(PinyinIndex.matchScore("重庆森林", "cqsl") >= 88)
        assertTrue(PinyinIndex.matchScore("重庆森林", "zqsl") >= 88)
        assertTrue(PinyinIndex.matchScore("长安三万里", "caswl") >= 88)
        assertTrue(PinyinIndex.matchScore("长安三万里", "zaswl") >= 88)
    }

    @Test
    fun englishLiteralStillMatches() {
        assertTrue(PinyinIndex.matchScore("The Matrix", "matrix") > 0)
        assertTrue(PinyinIndex.matchScore("三体 3 Body Problem", "3body") > 0)
        assertTrue(PinyinIndex.isLatinQuery("dxyjr"))
        assertTrue(!PinyinIndex.isLatinQuery("三体"))
    }

    @Test
    fun nonMatchingQueryScoresZero() {
        assertEquals(0, PinyinIndex.matchScore("多喜一家人", "zzzz"))
    }
}
