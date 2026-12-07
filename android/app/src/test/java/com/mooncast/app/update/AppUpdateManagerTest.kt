package com.mooncast.app.update

import com.mooncast.app.data.PrefsStore
import org.json.JSONException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import java.io.File

@RunWith(RobolectricTestRunner::class)
class AppUpdateManagerTest {

    private val ctx = RuntimeEnvironment.getApplication()
    private val prefs = PrefsStore(ctx)
    private val manager = AppUpdateManager(ctx, prefs)

    @Test
    fun parse_mobile_node() {
        val json = """
            {
              "mobile": {
                "version_code": 20205,
                "version_name": "2.2.5",
                "apk_url": "https://example.com/a.apk",
                "sha256": "abc"
              }
            }
        """.trimIndent()
        val info = manager.parseFlavorNode(json, "mobile")
        requireNotNull(info)
        assertEquals(20205, info.versionCode)
        assertEquals("2.2.5", info.versionName)
    }

    @Test
    fun parse_tv_empty_apk_preserves_empty_url() {
        val json = """{"tv":{"version_code":1,"apk_url":""}}"""
        val info = manager.parseFlavorNode(json, "tv")
        requireNotNull(info)
        assertEquals(1, info.versionCode)
        assertEquals("", info.apkUrl)
    }

    @Test
    fun invalid_manifest_json_parse_returns_null() {
        assertThrows(JSONException::class.java) {
            manager.parseFlavorNode("{ broken", "mobile")
        }
        assertEquals(null, manager.parseFlavorNode("""{"tv":{}}""", "mobile"))
    }

    @Test
    fun sha256_verify() {
        val file = File.createTempFile("mooncast-test", ".apk")
        file.writeText("mooncast")
        val digest = java.security.MessageDigest.getInstance("SHA-256")
            .digest("mooncast".toByteArray())
            .joinToString("") { "%02x".format(it) }
        assertTrue(manager.verifySha256(file, digest))
        assertFalse(manager.verifySha256(file, "deadbeef"))
        file.delete()
    }
}