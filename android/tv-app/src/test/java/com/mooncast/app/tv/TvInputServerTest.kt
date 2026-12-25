package com.mooncast.app.tv

import android.content.Context
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicBoolean

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [23])
class TvInputServerTest {

    private fun open(url: String, method: String = "GET"): HttpURLConnection =
        (URL(url).openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = 3000
            readTimeout = 3000
        }

    private fun postForm(base: String, text: String): HttpURLConnection {
        val body = "q=" + URLEncoder.encode(text, "UTF-8")
        return open("${base}push", "POST").apply {
            doOutput = true
            setRequestProperty("Content-Type", "application/x-www-form-urlencoded")
            setFixedLengthStreamingMode(body.toByteArray(Charsets.UTF_8).size)
            outputStream.use { it.write(body.toByteArray(Charsets.UTF_8)) }
        }
    }

    private fun postJson(base: String, json: String): HttpURLConnection {
        val bytes = json.toByteArray(Charsets.UTF_8)
        return open("${base}push", "POST").apply {
            doOutput = true
            setRequestProperty("Content-Type", "application/json; charset=utf-8")
            setFixedLengthStreamingMode(bytes.size)
            outputStream.use { it.write(bytes) }
        }
    }

    @Test
    fun phonePagePushesFormAndUtf8JsonRepeatedly() {
        val context: Context = RuntimeEnvironment.getApplication()
        val received = CopyOnWriteArrayList<String>()
        val server = TvInputServer(context) { text ->
            received.add(text)
            TvPushResult(true, "已推送到电视：$text")
        }
        val base = server.start() ?: error("server start failed")
        try {
            assertTrue(base.contains("/i/${server.sessionToken}/"))
            val page = open(base)
            assertEquals(200, page.responseCode)
            val html = page.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
            assertTrue(html.contains("手机输入"))
            assertTrue(html.contains("/i/${server.sessionToken}/push"))

            val formResp = postForm(base, "三体")
            assertEquals(200, formResp.responseCode)
            val formResult = formResp.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
            assertTrue(formResult.contains("已推送到电视"))
            formResp.disconnect()
            assertEquals("三体", received.last())

            // 同一会话允许连续多次推送
            val secondResp = postForm(base, "谢谢你来了")
            assertEquals(200, secondResp.responseCode)
            secondResp.inputStream.use { it.readBytes() }
            secondResp.disconnect()
            assertEquals("谢谢你来了", received.last())

            // UTF-8 JSON（中文）必须按字节读满 Content-Length 后解码，不能等到读超时
            val jsonResp = postJson(base, """{"q":"庆余年"}""")
            assertEquals(200, jsonResp.responseCode)
            val jsonResult = jsonResp.inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
            assertTrue(jsonResult.contains("已推送到电视：庆余年"))
            jsonResp.disconnect()
            assertEquals("庆余年", received.last())
            assertEquals(3, received.size)
        } finally {
            server.stop()
        }
    }

    @Test
    fun requestsWithoutValidSessionTokenAreRejected() {
        val context: Context = RuntimeEnvironment.getApplication()
        var calls = 0
        val server = TvInputServer(context) {
            calls++
            TvPushResult(true, "ok")
        }
        val base = server.start() ?: error("server start failed")
        try {
            val port = server.listenPort
            assertEquals(404, open("http://127.0.0.1:$port/").responseCode)
            assertEquals(404, open("http://127.0.0.1:$port/push", "POST").apply {
                doOutput = true
                setFixedLengthStreamingMode(0)
                outputStream.use { }
            }.responseCode)
            assertEquals(404, open("http://127.0.0.1:$port/i/00000000000000000000000000000000/").responseCode)
            assertEquals(404, open("${base}other").responseCode)
            assertEquals(0, calls)
        } finally {
            server.stop()
        }
    }

    @Test
    fun idleSessionExpiresAutomatically() {
        val context: Context = RuntimeEnvironment.getApplication()
        val expired = AtomicBoolean(false)
        val server = TvInputServer(context, idleTimeoutMs = 250L) { TvPushResult(true, "ok") }
        server.onSessionExpired = { expired.set(true) }
        val base = server.start() ?: error("server start failed")
        val deadline = System.currentTimeMillis() + 2500L
        while (!expired.get() && System.currentTimeMillis() < deadline) {
            Thread.sleep(50L)
        }
        assertTrue("idle session should expire", expired.get())
        assertFalse(server.isRunning)
        val failed = runCatching {
            open(base).responseCode == 200
        }.getOrDefault(false)
        assertFalse("expired server must not answer", failed)
    }
}
