package com.mooncast.app.api

import com.mooncast.core.BuildConfig
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.app.data.PrefsStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.Dns
import okhttp3.OkHttpClient
import okhttp3.Request
import android.util.Base64
import org.json.JSONArray
import org.json.JSONObject
import java.net.Inet4Address
import java.net.InetAddress
import java.net.URL
import java.util.concurrent.TimeUnit

data class EndpointEntry(
    val type: String,
    val url: String
)

data class HealthProbeResult(
    val url: String,
    val type: String,
    val ok: Boolean,
    val latencyMs: Long,
    val version: String = "",
    val error: String = ""
)

sealed class EndpointResolveResult {
    data class Success(
        val baseUrl: String,
        val source: String,
        val probes: List<HealthProbeResult>
    ) : EndpointResolveResult()

    data class NeedsFallback(
        val reason: String,
        val probes: List<HealthProbeResult> = emptyList()
    ) : EndpointResolveResult()
}

/**
 * 启动静默连通：拉明文 endpoints.json → 按数组顺序 2s 探活。
 * 本类从不弹 UI，失败只返回 [EndpointResolveResult.NeedsFallback]。
 */
class EndpointResolver(
    private val prefs: PrefsStore,
    baseClient: OkHttpClient = OkHttpClient()
) {

    init {
        seedBuildConfigDefaults()
    }

    private val ipv4FirstDns = object : Dns {
        override fun lookup(hostname: String): List<InetAddress> {
            return Dns.SYSTEM.lookup(hostname).sortedBy { if (it is Inet4Address) 0 else 1 }
        }
    }

    private val subClient: OkHttpClient = baseClient.newBuilder()
        .dns(ipv4FirstDns)
        .connectTimeout(4500, TimeUnit.MILLISECONDS)
        .readTimeout(4500, TimeUnit.MILLISECONDS)
        .build()

    private val probeClientLan: OkHttpClient = baseClient.newBuilder()
        .connectTimeout(1800, TimeUnit.MILLISECONDS)
        .readTimeout(1800, TimeUnit.MILLISECONDS)
        .build()

    private val probeClientWan: OkHttpClient = baseClient.newBuilder()
        .dns(ipv4FirstDns)
        .connectTimeout(3500, TimeUnit.MILLISECONDS)
        .readTimeout(3500, TimeUnit.MILLISECONDS)
        .build()

    private val bgScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    suspend fun resolveOnStartup(): EndpointResolveResult = withContext(Dispatchers.IO) {
        seedBuildConfigDefaults()

        val subUrl = prefs.subscriptionUrl
        DiagnosticLog.i(
            "boot",
            "resolve sub=${subUrl.isNotBlank()} " +
                "buildDefault=${BuildConfig.DEFAULT_SUB_URL.isNotBlank()} " +
                "cached=${prefs.lastActiveServerUrl.isNotBlank()} " +
                "manual=${prefs.manualServerUrl.isNotBlank()}"
        )

        val probedUrls = linkedSetOf<String>()
        val allProbes = mutableListOf<HealthProbeResult>()

        // 1. Fast Path (Cache-First / SWR): probe manual + lastActive + cached endpoints without waiting for Gitee
        val fastCandidates = buildList {
            prefs.manualServerUrl.takeIf { it.isNotBlank() }?.let { add(EndpointEntry("manual", it)) }
            prefs.lastActiveServerUrl.takeIf { it.isNotBlank() }?.let { add(EndpointEntry("last_active", it)) }
            addAll(readCachedEntries())
        }.filter {
            val clean = PrefsStore.normalizeBaseUrl(it.url)
            clean.isNotBlank() && probedUrls.add(clean)
        }

        if (fastCandidates.isNotEmpty()) {
            val fastProbes = probeAllInPriorityOrder(fastCandidates)
            allProbes.addAll(fastProbes)
            val winner = fastProbes.firstOrNull { it.ok }
            if (winner != null) {
                prefs.lastActiveServerUrl = winner.url
                if (subUrl.isNotBlank()) {
                    bgScope.launch {
                        runCatching {
                            val raw = fetchText(subUrl)
                            val entries = parseEndpointsJson(raw)
                            if (entries.isNotEmpty()) persistEndpointsCache(entries)
                        }
                    }
                }
                return@withContext EndpointResolveResult.Success(
                    baseUrl = winner.url,
                    source = "cache:${winner.type}",
                    probes = allProbes
                )
            }
        }

        // 2. Cold / Fallback Path: fetch subscription & probe only unseen URLs
        if (subUrl.isNotBlank()) {
            val subResult = tryResolveFromSubscription(subUrl, probedUrls, allProbes)
            if (subResult is EndpointResolveResult.Success) {
                prefs.lastActiveServerUrl = subResult.baseUrl
                return@withContext subResult
            }
            return@withContext subResult
        }

        EndpointResolveResult.NeedsFallback(
            reason = if (subUrl.isBlank() && prefs.manualServerUrl.isBlank()) {
                "尚未配置月映订阅或服务器地址"
            } else {
                "全部线路暂时连不上，请填写月映服务器地址"
            },
            probes = allProbes
        )
    }

    suspend fun resolveFresh(): EndpointResolveResult = withContext(Dispatchers.IO) {
        seedBuildConfigDefaults()

        val manual = prefs.manualServerUrl.trim()
        if (manual.isNotBlank()) {
            val probe = probeSingleUrl(manual, "manual")
            if (probe.ok) {
                prefs.lastActiveServerUrl = probe.url
                return@withContext EndpointResolveResult.Success(
                    baseUrl = probe.url,
                    source = "manual",
                    probes = listOf(probe)
                )
            }
            if (prefs.subscriptionUrl.isBlank()) {
                return@withContext EndpointResolveResult.NeedsFallback(
                    reason = probe.error.ifBlank { "无法连接手动服务器" },
                    probes = listOf(probe)
                )
            }
        }

        val subUrl = prefs.subscriptionUrl.trim()
        if (subUrl.isNotBlank()) {
            val subResult = tryResolveFromSubscription(subUrl)
            if (subResult is EndpointResolveResult.Success) {
                prefs.lastActiveServerUrl = subResult.baseUrl
            }
            return@withContext subResult
        }

        EndpointResolveResult.NeedsFallback("尚未配置月映订阅或服务器地址")
    }

    private fun readCachedEntries(): List<EndpointEntry> {
        val raw = prefs.cachedEndpointsJson
        if (raw.isBlank()) return emptyList()
        return runCatching {
            val arr = JSONArray(raw)
            buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    val url = o.optString("url", "")
                    if (url.isNotBlank()) add(EndpointEntry(o.optString("type", "cached"), url))
                }
            }
        }.getOrDefault(emptyList())
    }

    private fun seedBuildConfigDefaults() {
        val defaultUrl = BuildConfig.DEFAULT_SUB_URL.trim()
        if (defaultUrl.isBlank()) {
            DiagnosticLog.e("boot", "BuildConfig.DEFAULT_SUB_URL empty — APK 未注入默认订阅")
            return
        }
        val saved = prefs.subscriptionUrl.trim()
        val isLegacyEnc = saved.endsWith(".enc", ignoreCase = true)
        if ((!prefs.subscriptionUserTouched && saved.isBlank()) || isLegacyEnc) {
            prefs.subscriptionUrl = defaultUrl
            DiagnosticLog.i("boot", "seeded/migrated default subscription url (legacyEnc=$isLegacyEnc)")
        }
    }

    private suspend fun tryResolveFromSubscription(
        subUrl: String,
        probedUrls: MutableSet<String> = linkedSetOf(),
        allProbes: MutableList<HealthProbeResult> = mutableListOf()
    ): EndpointResolveResult {
        val raw = try {
            fetchText(subUrl)
        } catch (e: Exception) {
            DiagnosticLog.e("boot", "fetch subscription failed", e)
            val hint = subscriptionFetchErrorMessage(e.message ?: "网络异常")
            return EndpointResolveResult.NeedsFallback(hint, probes = allProbes)
        }

        val entries = parseEndpointsJson(raw)
        if (entries.isEmpty()) {
            return EndpointResolveResult.NeedsFallback("订阅中未包含有效月映地址", probes = allProbes)
        }
        persistEndpointsCache(entries)

        val unseen = entries.filter {
            val clean = PrefsStore.normalizeBaseUrl(it.url)
            clean.isNotBlank() && probedUrls.add(clean)
        }
        val probes = if (unseen.isNotEmpty()) probeAllInPriorityOrder(unseen) else emptyList()
        allProbes.addAll(probes)
        val winner = probes.firstOrNull { it.ok }
        return if (winner != null) {
            EndpointResolveResult.Success(
                baseUrl = winner.url,
                source = "subscription:${winner.type}",
                probes = allProbes
            )
        } else {
            DiagnosticLog.e(
                "boot",
                "all subscription endpoints down: " + allProbes.joinToString { "${it.type}:${it.error.ifBlank { "fail" }}" }
            )
            EndpointResolveResult.NeedsFallback(
                reason = "订阅中的 ${allProbes.size} 路地址均无法连通",
                probes = allProbes
            )
        }
    }

    internal fun parseEndpointsJson(raw: String): List<EndpointEntry> {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return emptyList()
        return runCatching {
            if (trimmed.startsWith("[")) {
                val arr = JSONArray(trimmed)
                return@runCatching (0 until arr.length()).mapNotNull { i ->
                    val url = arr.optString(i).trim()
                    if (url.isBlank()) null else EndpointEntry("url$i", url)
                }
            }
            val json = JSONObject(trimmed)
            val urls = json.optJSONArray("urls")
            if (urls != null && urls.length() > 0) {
                return@runCatching (0 until urls.length()).mapNotNull { i ->
                    val url = urls.optString(i).trim()
                    if (url.isBlank()) null else EndpointEntry("url$i", url)
                }
            }
            val priority = json.optJSONArray("priority")
            if (priority != null) {
                return@runCatching (0 until priority.length()).mapNotNull { i ->
                    val o = priority.optJSONObject(i) ?: return@mapNotNull null
                    val url = o.optString("url").trim()
                    if (url.isBlank()) null else EndpointEntry(o.optString("key", "p$i"), url)
                }
            }
            val endpoints = json.optJSONArray("endpoints")
            if (endpoints != null && endpoints.length() > 0) {
                return@runCatching (0 until endpoints.length()).mapNotNull { i ->
                    val o = endpoints.optJSONObject(i) ?: return@mapNotNull null
                    val url = o.optString("url").trim()
                    if (url.isBlank()) null
                    else EndpointEntry(
                        o.optString("key", o.optString("type", "e$i")),
                        url
                    )
                }
            }
            emptyList()
        }.getOrDefault(emptyList())
    }

    private fun persistEndpointsCache(entries: List<EndpointEntry>) {
        val arr = JSONArray()
        entries.forEach { e ->
            arr.put(JSONObject().put("type", e.type).put("url", e.url))
        }
        prefs.cachedEndpointsJson = arr.toString()
    }

    private suspend fun tryResolveFromCachedEndpoints(): EndpointResolveResult.Success? {
        val raw = prefs.cachedEndpointsJson
        if (raw.isBlank()) return null
        val entries = runCatching {
            val arr = JSONArray(raw)
            buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    val url = o.optString("url", "")
                    if (url.isNotBlank()) add(EndpointEntry(o.optString("type", "cached"), url))
                }
            }
        }.getOrDefault(emptyList())
        if (entries.isEmpty()) return null
        DiagnosticLog.i("boot", "trying ${entries.size} cached endpoints")
        val probes = probeAllInPriorityOrder(entries)
        val winner = probes.firstOrNull { it.ok } ?: return null
        prefs.lastActiveServerUrl = winner.url
        return EndpointResolveResult.Success(
            baseUrl = winner.url,
            source = "cache:${winner.type}",
            probes = probes
        )
    }

    private suspend fun tryProbeManualAndCached(): EndpointResolveResult.Success? {
        val candidates = listOfNotNull(
            prefs.manualServerUrl.takeIf { it.isNotBlank() }?.let { EndpointEntry("manual", it) },
            prefs.lastActiveServerUrl.takeIf { it.isNotBlank() }?.let { EndpointEntry("cached", it) }
        ).distinctBy { it.url }

        if (candidates.isEmpty()) return null
        val probes = probeAllInPriorityOrder(candidates)
        val winner = probes.firstOrNull { it.ok } ?: return null
        prefs.lastActiveServerUrl = winner.url
        return EndpointResolveResult.Success(
            baseUrl = winner.url,
            source = winner.type,
            probes = probes
        )
    }

    suspend fun probeAllInPriorityOrder(entries: List<EndpointEntry>): List<HealthProbeResult> =
        coroutineScope {
            entries.map { entry ->
                async(Dispatchers.IO) {
                    probeSingleUrl(entry.url, entry.type)
                }
            }.awaitAll()
        }

    suspend fun probeSingleUrlAsync(rawUrl: String, type: String = "manual"): HealthProbeResult =
        withContext(Dispatchers.IO) { probeSingleUrl(rawUrl, type) }

    fun probeSingleUrl(rawUrl: String, type: String = "manual"): HealthProbeResult {
        val baseUrl = PrefsStore.normalizeBaseUrl(rawUrl)
        if (baseUrl.isEmpty()) {
            return HealthProbeResult("", type, ok = false, latencyMs = 0, error = "地址为空")
        }
        val start = System.currentTimeMillis()
        val req = Request.Builder()
            .url("$baseUrl/api/v1/health")
            .get()
            .build()
        val client = if (isLanHost(baseUrl)) probeClientLan else probeClientWan
        return try {
            client.newCall(req).execute().use { resp ->
                val elapsed = System.currentTimeMillis() - start
                val body = resp.body?.string().orEmpty()
                if (!resp.isSuccessful) {
                    return HealthProbeResult(
                        url = baseUrl,
                        type = type,
                        ok = false,
                        latencyMs = elapsed,
                        error = "HTTP ${resp.code}"
                    )
                }
                val json = JSONObject(body)
                val data = json.optJSONObject("data") ?: json
                val status = data.optString("status", "")
                val app = data.optString("app", "")
                val version = data.optString("version", "")
                val isMoonCast = status.equals("ok", ignoreCase = true) ||
                    app.equals("MoonCast", ignoreCase = true)
                HealthProbeResult(
                    url = baseUrl,
                    type = type,
                    ok = isMoonCast,
                    latencyMs = elapsed,
                    version = version,
                    error = if (isMoonCast) "" else "非月映服务响应"
                )
            }
        } catch (e: Exception) {
            DiagnosticLog.e("boot", "probe ${e.javaClass.simpleName}: ${e.message}")
            HealthProbeResult(
                url = baseUrl,
                type = type,
                ok = false,
                latencyMs = System.currentTimeMillis() - start,
                error = humanProbeError(e)
            )
        }
    }

    private fun isLanHost(baseUrl: String): Boolean {
        val host = runCatching { URL(baseUrl).host.lowercase() }.getOrDefault("")
        return host.startsWith("192.168.") || host.startsWith("10.") ||
            host.matches(Regex("""^172\.(1[6-9]|2\d|3[01])\..*"""))
    }

    internal fun humanProbeError(e: Exception): String {
        val n = e.javaClass.simpleName
        return when (n) {
            "SocketTimeoutException", "InterruptedIOException" -> "连接超时"
            "UnknownHostException" -> "域名解析失败"
            "SSLException", "SSLHandshakeException", "CertificateException" -> "证书校验失败"
            else -> e.message?.takeIf { it.isNotBlank() } ?: "连接失败"
        }
    }

    private fun fetchText(url: String): String {
        val trimmed = url.trim()
        return fetchTextWithFallback(trimmed)
    }

    internal fun fetchTextWithFallback(primaryUrl: String): String {
        val tried = linkedSetOf<String>()
        fun tryUrl(url: String): String? {
            if (!tried.add(url)) return null
            val body = runCatching { fetchTextOnce(url) }.getOrNull() ?: run {
                val api = giteeContentsApiUrl(url) ?: return null
                runCatching { fetchGiteeApiContent(api) }.getOrNull()
            } ?: return null
            if (!looksLikeEndpointsJson(body)) return null
            if (parseEndpointsJson(body).isEmpty()) return null
            return body
        }
        tryUrl(primaryUrl)?.let { return it }
        if (!prefs.subscriptionUserTouched) {
            val default = BuildConfig.DEFAULT_SUB_URL.trim()
            if (default.isNotBlank() && default != primaryUrl) {
                tryUrl(default)?.let { return it }
            }
        }
        throw IllegalStateException("订阅内容无效或无法解析")
    }

    internal fun looksLikeEndpointsJson(raw: String): Boolean {
        val t = raw.trim()
        return t.startsWith("[") || t.startsWith("{")
    }

    private fun fetchTextOnce(url: String): String {
        val req = Request.Builder()
            .url(url)
            .header("User-Agent", "MoonCastAndroid/${BuildConfig.VERSION_NAME}")
            .get()
            .build()
        subClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw IllegalStateException("HTTP ${resp.code}")
            }
            return resp.body?.string().orEmpty()
        }
    }

    private fun fetchGiteeApiContent(apiUrl: String): String {
        val req = Request.Builder().url(apiUrl).get().build()
        subClient.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) throw IllegalStateException("HTTP ${resp.code}")
            val body = resp.body?.string().orEmpty()
            val content = JSONObject(body).optString("content").orEmpty()
            if (content.isBlank()) throw IllegalStateException("empty gitee content")
            val decoded = Base64.decode(content.replace("\n", ""), Base64.DEFAULT)
            return String(decoded, Charsets.UTF_8)
        }
    }

    internal fun giteeContentsApiUrl(rawUrl: String): String? = Companion.giteeContentsApiUrl(rawUrl)

    companion object {
        fun giteeContentsApiUrl(rawUrl: String): String? {
            return runCatching {
                val u = URL(rawUrl)
                if (!u.host.equals("gitee.com", ignoreCase = true)) return null
                val parts = u.path.trim('/').split('/')
                if (parts.size < 5) return null
                val owner = parts[0]
                val repo = parts[1]
                if (!parts[2].equals("raw", ignoreCase = true)) return null
                val branch = parts[3]
                val file = parts.drop(4).joinToString("/")
                "https://gitee.com/api/v5/repos/$owner/$repo/contents/$file?ref=$branch"
            }.getOrNull()
        }

        fun subscriptionFetchErrorMessage(err: String): String {
            val e = err.lowercase()
            return when {
                e.contains("403") || e.contains("401") ->
                    "订阅仓未公开访问，请先手动填一次月映地址（下次会记住）"
                e.contains("404") ->
                    "公开订阅仓缺少 endpoints.json 文件，请先填一次月映地址"
                else -> "拉取订阅失败，已尝试本地缓存"
            }
        }
    }
}
