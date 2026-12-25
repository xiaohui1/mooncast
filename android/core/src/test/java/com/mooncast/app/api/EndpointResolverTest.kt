package com.mooncast.app.api

import com.mooncast.core.BuildConfig
import com.mooncast.app.data.PrefsStore
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment

@RunWith(RobolectricTestRunner::class)
class EndpointResolverTest {

    private val resolver: EndpointResolver
        get() = EndpointResolver(PrefsStore(RuntimeEnvironment.getApplication()))

    @Test
    fun parse_array_urls() {
        val raw = """["https://a.example","https://b.example"]"""
        val list = resolver.parseEndpointsJson(raw)
        assertEquals(2, list.size)
        assertEquals("https://a.example", list[0].url)
    }

    @Test
    fun parse_urls_object() {
        val raw = """{"urls":["https://a.example"]}"""
        val list = resolver.parseEndpointsJson(raw)
        assertEquals(1, list.size)
    }

    @Test
    fun parse_priority_object() {
        val raw = """{"priority":[{"key":"home","url":"https://a.example"}]}"""
        val list = resolver.parseEndpointsJson(raw)
        assertEquals("home", list[0].type)
    }

    @Test
    fun parse_endpoints_object() {
        val raw = """{"endpoints":[{"type":"lan","key":"nas","url":"https://a.example"}]}"""
        val list = resolver.parseEndpointsJson(raw)
        assertEquals("nas", list[0].type)
    }

    @Test
    fun subscription_error_layers() {
        assertTrue(
            EndpointResolver.subscriptionFetchErrorMessage("HTTP 403").contains("未公开")
        )
        assertTrue(
            EndpointResolver.subscriptionFetchErrorMessage("HTTP 404").contains("缺少 endpoints")
        )
        assertEquals(
            "拉取订阅失败，已尝试本地缓存",
            EndpointResolver.subscriptionFetchErrorMessage("timeout")
        )
    }

    @Test
    fun gitee_api_url_parsed() {
        val api = resolver.giteeContentsApiUrl(
            "https://gitee.com/owner/repo/raw/master/endpoints.json"
        )
        assertTrue(api!!.contains("/api/v5/repos/owner/repo/contents/endpoints.json"))
    }

    @Test
    fun looks_like_endpoints_json_rejects_html() {
        assertFalse(resolver.looksLikeEndpointsJson("<html><body>error</body></html>"))
        assertTrue(resolver.looksLikeEndpointsJson("""{"urls":["https://a.example"]}"""))
    }

    @Test
    fun legacy_enc_subscription_migrated_on_init() {
        val default = BuildConfig.DEFAULT_SUB_URL.trim()
        if (default.isBlank() || default.endsWith(".enc", ignoreCase = true)) {
            return
        }
        val prefs = PrefsStore(RuntimeEnvironment.getApplication())
        prefs.subscriptionUrl = "https://example.com/old.enc"
        EndpointResolver(prefs)
        assertEquals(default, prefs.subscriptionUrl)
    }

    @Test
    fun user_cleared_subscription_not_reseeded() {
        val prefs = PrefsStore(RuntimeEnvironment.getApplication())
        prefs.subscriptionUserTouched = true
        prefs.subscriptionUrl = ""
        EndpointResolver(prefs)
        assertEquals("", prefs.subscriptionUrl)
    }
}