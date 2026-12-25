package com.mooncast.app.api

import com.mooncast.app.data.PrefsStore
import com.mooncast.app.debug.DiagnosticLog
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONArray
import org.json.JSONObject
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

class ApiException(val statusCode: Int, val errCode: String, message: String) : Exception(message)

/**
 * 月映 REST 封装。所有接口统一包在 `{"code":0,"data":...}` 中。
 * Cookie + Bearer 均从 [PrefsStore] 读取，播放 302 直链时不要把本对象的鉴权头带给 CDN。
 */
class MoonCastApiClient(
    private val prefs: PrefsStore
) {
    val httpClient: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(25, TimeUnit.SECONDS)
        .writeTimeout(15, TimeUnit.SECONDS)
        .followRedirects(true)
        .followSslRedirects(true)
        .build()

    private val jsonMediaType = "application/json; charset=utf-8".toMediaType()

    fun baseUrl(): String = prefs.resolveEffectiveBaseUrl()

    fun resolveAbsoluteUrl(pathOrUrl: String): String {
        val raw = pathOrUrl.trim()
        if (raw.isEmpty()) return ""
        if (raw.startsWith("http://", true) || raw.startsWith("https://", true)) {
            return raw
        }
        val base = baseUrl().trimEnd('/')
        if (base.isEmpty()) return raw
        return if (raw.startsWith("/")) "$base$raw" else "$base/$raw"
    }

    fun authHeadersMap(): Map<String, String> {
        val map = linkedMapOf<String, String>()
        val token = prefs.authToken
        val cookie = prefs.cookieHeader
        if (token.isNotBlank()) {
            map["Authorization"] = "Bearer $token"
        }
        if (cookie.isNotBlank()) {
            map["Cookie"] = cookie
        }
        return map
    }

    suspend fun me(): UserMe = withContext(Dispatchers.IO) {
        val data = requestJson("GET", "/api/v1/auth/me")
        val obj = data as? JSONObject ?: JSONObject()
        UserMe(
            authenticated = obj.optBoolean("authenticated", false),
            id = obj.optLong("id", 0),
            username = obj.optString("username", ""),
            displayName = obj.optString("display_name", ""),
            role = obj.optString("role", "guest")
        )
    }

    suspend fun login(username: String, password: String): UserMe = withContext(Dispatchers.IO) {
        val body = JSONObject().apply {
            put("username", username.trim())
            put("password", password)
        }
        val (obj, setCookies) = requestJsonWithCookies("POST", "/api/v1/auth/login", body)
        val jsonObj = obj as? JSONObject ?: JSONObject()
        val token = jsonObj.optString("token", "")
        if (token.isNotEmpty()) {
            prefs.authToken = token
        }
        if (setCookies.isNotEmpty()) {
            prefs.cookieHeader = mergeCookieHeaders(prefs.cookieHeader, setCookies)
        }
        UserMe(
            authenticated = true,
            id = jsonObj.optLong("id", 0),
            username = jsonObj.optString("username", username.trim()),
            displayName = jsonObj.optString("display_name", username.trim()),
            role = jsonObj.optString("role", "user"),
            token = token
        )
    }

    suspend fun startTvQr(): TvQrStartResult = withContext(Dispatchers.IO) {
        val obj = requestJson("POST", "/api/v1/auth/tv-qr/start", JSONObject()) as? JSONObject
            ?: JSONObject()
        // 后端字段名是 code，不是 token；TvQrStartResult.token 实际存配对码
        val code = obj.optString("code", obj.optString("token", ""))
        val qrUrl = obj.optString("qr_url", "").ifBlank {
            if (code.isNotBlank() && baseUrl().isNotBlank()) "${baseUrl()}/?tv_qr=$code" else ""
        }
        TvQrStartResult(
            token = code,
            qrUrl = qrUrl,
            qrImage = obj.optString("qr_image", ""),
            expiresIn = obj.optInt("expires_in", 300)
        )
    }

    suspend fun pollTvQr(token: String): TvQrPollResult = withContext(Dispatchers.IO) {
        val q = encode(token)
        val obj = requestJson("GET", "/api/v1/auth/tv-qr/poll?code=$q") as? JSONObject
            ?: JSONObject()
        val jwt = obj.optString("token", "")
        val status = obj.optString("status", "waiting")
        if (status == "confirmed" && jwt.isNotEmpty()) {
            prefs.authToken = jwt
        }
        val userObj = obj.optJSONObject("user")
        TvQrPollResult(
            status = status,
            token = jwt,
            username = userObj?.optString("username", "") ?: obj.optString("username", ""),
            displayName = userObj?.optString("display_name", "") ?: obj.optString("display_name", ""),
            message = obj.optString("message", "")
        )
    }

    suspend fun doubanHome(): DoubanHome = withContext(Dispatchers.IO) {
        val obj = requestJson("GET", "/api/v1/douban/home") as? JSONObject ?: JSONObject()
        val tabsArr = obj.optJSONArray("tabs") ?: JSONArray()
        val tabs = buildList {
            for (i in 0 until tabsArr.length()) {
                val t = tabsArr.optJSONObject(i) ?: continue
                add(DoubanTab(t.optString("id", ""), t.optString("name", "")))
            }
        }
        val cat = obj.optJSONObject("category") ?: JSONObject()
        val items = parseDoubanItems(cat.optJSONArray("items"))
        DoubanHome(
            tabs = tabs,
            activeTab = obj.optString("active_tab", ""),
            items = items
        )
    }

    suspend fun doubanCategory(id: String, page: Int = 1): List<DoubanItem> =
        withContext(Dispatchers.IO) {
            val obj = requestJson(
                "GET",
                "/api/v1/douban/category?id=${encode(id)}&page=$page"
            ) as? JSONObject ?: JSONObject()
            parseDoubanItems(obj.optJSONArray("items"))
        }

    suspend fun listHistory(): List<WatchHistoryItem> = withContext(Dispatchers.IO) {
        val arr = requestJson("GET", "/api/v1/history") as? JSONArray ?: JSONArray()
        buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                add(parseWatchHistoryItem(o))
            }
        }
    }

    suspend fun resumeHistory(
        historyId: Long,
        clientType: String,
        timeoutSeconds: Long = 90L
    ): ResumeHistoryResponse = withContext(Dispatchers.IO) {
        val body = JSONObject().apply {
            put("history_id", historyId)
            put("client_type", clientType)
        }
        val obj = requestJson("POST", "/api/v1/history/resume", body, timeoutSeconds) as? JSONObject
            ?: JSONObject()
        ResumeHistoryResponse(
            mode = obj.optString("mode", ""),
            history = obj.optJSONObject("history")?.let { parseWatchHistoryItem(it) },
            play = obj.optJSONObject("play")?.let { parsePlayInfo(it) },
            session = obj.optJSONObject("session")?.let { parsePreviewSession(it) },
            subtitles = parseCloudSubtitles(obj.optJSONArray("subtitles") ?: JSONArray()),
            libraryItemId = obj.optLong("library_item_id", 0L)
        )
    }

    suspend fun upsertHistory(
        mediaKey: String,
        title: String,
        quarkFid: String,
        episodeName: String,
        positionSec: Double,
        durationSec: Double,
        posterPath: String = "",
        shareUrl: String = "",
        sharePwd: String = "",
        shareFid: String = ""
    ) = withContext(Dispatchers.IO) {
        if (mediaKey.isBlank()) return@withContext
        val body = JSONObject().apply {
            put("media_key", mediaKey)
            put("title", title)
            put("quark_fid", quarkFid)
            put("episode_name", episodeName)
            put("position_sec", positionSec)
            put("duration_sec", durationSec)
            if (posterPath.isNotBlank()) put("poster_path", posterPath)
            if (shareUrl.isNotBlank()) put("share_url", shareUrl)
            if (sharePwd.isNotBlank()) put("share_pwd", sharePwd)
            if (shareFid.isNotBlank()) put("share_fid", shareFid)
        }
        runCatching { requestJson("PUT", "/api/v1/history", body) }
            .onFailure { err ->
                com.mooncast.app.debug.DiagnosticLog.e("history", "upsertHistory failed key=$mediaKey", err)
            }
    }

    suspend fun getSkipMarks(mediaKey: String): SkipMarks = withContext(Dispatchers.IO) {
        val obj = requestJson(
            "GET",
            "/api/v1/skipmarks?media_key=${encode(mediaKey)}"
        ) as? JSONObject ?: JSONObject()
        SkipMarks(
            mediaKey = obj.optString("media_key", mediaKey),
            introSec = obj.optDouble("intro_sec", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0,
            outroSec = obj.optDouble("outro_sec", 0.0).takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        )
    }

    suspend fun upsertSkipMarks(mediaKey: String, introSec: Double, outroSec: Double) {
        withContext(Dispatchers.IO) {
            val body = JSONObject().apply {
                put("media_key", mediaKey)
                put("intro_sec", introSec.coerceAtLeast(0.0))
                put("outro_sec", outroSec.coerceAtLeast(0.0))
            }
            requestJson("PUT", "/api/v1/skipmarks", body)
        }
    }

    /**
     * 分享直存收藏：把指定分享目录下的文件转存到当前用户的夸克影库并刮削。
     * 供 TV 端搜索目录页的「收藏到影库」使用；手机端未调用，不影响现有逻辑。
     */
    suspend fun collectShareDirect(
        shareUrl: String,
        sharePwd: String = "",
        fileIds: List<String>,
        title: String,
        mediaType: String = "",
        enableTracking: Boolean = false,
        timeoutSeconds: Long = 120L
    ): MediaItem? = withContext(Dispatchers.IO) {
        val body = JSONObject().apply {
            put("share_url", shareUrl)
            put("share_pwd", sharePwd)
            put("file_ids", JSONArray(fileIds))
            put("title", title)
            if (mediaType.isNotBlank()) put("media_type", mediaType)
            if (enableTracking) put("enable_tracking", true)
        }
        val obj = requestJson("POST", "/api/v1/share/collect", body, timeoutSeconds) as? JSONObject
            ?: JSONObject()
        obj.optJSONObject("media_item")?.let { parseMediaItem(it) }
    }

    suspend fun listLibrary(type: String = "all", query: String = ""): List<MediaItem> =
        withContext(Dispatchers.IO) {
            val arr = requestJson(
                "GET",
                "/api/v1/library?type=${encode(type)}&q=${encode(query)}"
            ) as? JSONArray ?: JSONArray()
            buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    add(parseMediaItem(o))
                }
            }
        }

    suspend fun getLibraryItem(id: Long): MediaItem = withContext(Dispatchers.IO) {
        val o = requestJson("GET", "/api/v1/library/$id") as? JSONObject ?: JSONObject()
        parseMediaItem(o)
    }

    suspend fun getLibrarySubtitles(id: Long): List<CloudSubtitle> = withContext(Dispatchers.IO) {
        val arr = requestJson("GET", "/api/v1/library/$id/subtitles") as? JSONArray ?: JSONArray()
        parseCloudSubtitles(arr)
    }

    suspend fun search(kw: String, cursor: Int = 0, limit: Int = 20): List<SearchItem> =
        withContext(Dispatchers.IO) {
            val obj = requestJson(
                "GET",
                "/api/v1/search?kw=${encode(kw)}&refresh=0&cursor=$cursor&limit=$limit"
            ) as? JSONObject ?: JSONObject()
            val arr = obj.optJSONArray("items") ?: JSONArray()
            buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    val tagsArr = o.optJSONArray("tags") ?: JSONArray()
                    val tags = buildList {
                        for (j in 0 until tagsArr.length()) {
                            add(tagsArr.optString(j, ""))
                        }
                    }.filter { it.isNotBlank() }
                    add(
                        SearchItem(
                            url = o.optString("url", ""),
                            password = o.optString("password", ""),
                            title = o.optString("title", ""),
                            source = o.optString("source", ""),
                            datetime = o.optString("datetime", ""),
                            tags = tags,
                            score = o.optDouble("score", 0.0),
                            verified = o.optBoolean("verified", false)
                        )
                    )
                }
            }
        }

    suspend fun preparePreview(
        shareUrl: String,
        sharePwd: String = "",
        titleHint: String = "",
        mediaType: String = "movie",
        fileIds: List<String> = emptyList(),
        timeoutSeconds: Long = 25L
    ): PreparePreviewResult = withContext(Dispatchers.IO) {
        val body = JSONObject().apply {
            put("share_url", shareUrl)
            put("share_pwd", sharePwd)
            put("title_hint", titleHint)
            put("media_type", mediaType)
            if (fileIds.isNotEmpty()) {
                put("file_ids", JSONArray(fileIds))
            }
            put("client_type", "apk")
        }
        val obj = requestJson("POST", "/api/v1/preview/prepare", body, timeoutSeconds) as? JSONObject ?: JSONObject()
        val sess = obj.optJSONObject("session") ?: JSONObject()
        val play = parsePlayInfo(obj.optJSONObject("play") ?: JSONObject())
        val subs = parseCloudSubtitles(obj.optJSONArray("subtitles") ?: JSONArray())
        PreparePreviewResult(
            sessionId = sess.optString("id", ""),
            primaryFid = play.fileId.ifBlank { sess.optString("primary_fid", "") },
            fileName = sess.optString("file_name", play.fileName),
            mediaType = sess.optString("media_type", mediaType),
            play = play,
            subtitles = subs
        )
    }

    suspend fun switchShareFile(
        sessionId: String,
        shareFid: String,
        fileName: String,
        timeoutSeconds: Long = 25L
    ): PreparePreviewResult = withContext(Dispatchers.IO) {
        val body = JSONObject()
            .put("share_fid", shareFid)
            .put("file_name", fileName)
            .put("client_type", "apk")
        val obj = requestJson(
            "POST",
            "/api/v1/preview/${encode(sessionId)}/switch-share-file",
            body,
            timeoutSeconds
        ) as? JSONObject ?: JSONObject()
        val sess = obj.optJSONObject("session") ?: JSONObject()
        val play = parsePlayInfo(obj.optJSONObject("play") ?: JSONObject())
        val subs = parseCloudSubtitles(obj.optJSONArray("subtitles") ?: JSONArray())
        PreparePreviewResult(
            sessionId = sess.optString("id", sessionId).ifBlank { sessionId },
            primaryFid = play.fileId.ifBlank { sess.optString("primary_fid", "") },
            fileName = play.fileName.ifBlank { sess.optString("file_name", "") }.ifBlank { fileName },
            mediaType = sess.optString("media_type", "tv").ifBlank { "tv" },
            play = play,
            subtitles = subs
        )
    }

    suspend fun inspectShare(
        shareUrl: String,
        sharePwd: String = "",
        timeoutSeconds: Long = 25L
    ): List<ShareFileItem> = withContext(Dispatchers.IO) {
        val body = JSONObject()
            .put("share_url", shareUrl)
            .put("share_pwd", sharePwd)
        // 深目录分享需要逐层请求夸克，25 秒容易在中途超时；目录页单独给更长的读取时间。
        val obj = requestJson("POST", "/api/v1/share/inspect", body, timeoutSeconds) as? JSONObject ?: JSONObject()
        val arr = obj.optJSONArray("files") ?: JSONArray()
        buildList {
            for (i in 0 until arr.length()) {
                val f = arr.optJSONObject(i) ?: continue
                add(
                    ShareFileItem(
                        fid = f.optString("fid", ""),
                        fileName = f.optString("file_name", ""),
                        relPath = f.optString("rel_path", ""),
                        size = f.optLong("size", 0L),
                        isVideo = f.optBoolean("is_video", false),
                        isSubtitle = f.optBoolean("is_subtitle", false)
                    )
                )
            }
        }
    }

    suspend fun heartbeatPreview(sessionId: String) = withContext(Dispatchers.IO) {
        if (sessionId.isBlank()) return@withContext
        runCatching {
            requestJson("POST", "/api/v1/preview/${encode(sessionId)}/heartbeat", JSONObject())
        }
    }

    suspend fun destroyPreview(sessionId: String) = withContext(Dispatchers.IO) {
        if (sessionId.isBlank()) return@withContext
        runCatching {
            requestJson("DELETE", "/api/v1/preview/${encode(sessionId)}")
        }.onFailure { err ->
            DiagnosticLog.w("preview", "destroyPreview failed sid=$sessionId: ${err.message}")
        }
    }

    suspend fun resolveRoomPlay(roomId: String, episodeId: Long): PlayInfo = withContext(Dispatchers.IO) {
        val q = buildString {
            append("?client=apk")
            if (episodeId > 0) append("&episode_id=$episodeId")
        }
        val obj = requestJson(
            "GET",
            "/api/v1/rooms/${encode(roomId)}/play$q"
        ) as? JSONObject ?: JSONObject()
        parsePlayInfo(obj)
    }

    suspend fun resolvePlay(fid: String): PlayInfo = withContext(Dispatchers.IO) {
        val obj = requestJson("GET", "/api/v1/play/${encode(fid)}?client=apk") as? JSONObject
            ?: JSONObject()
        val info = parsePlayInfo(obj)
        val tcSummary = info.transcodes.joinToString { tc ->
            "${tc.resolution}:302=${tc.stream302Url.isNotBlank()}/m3u8=${tc.m3u8Url.isNotBlank()}"
        }
        DiagnosticLog.i(
            "api",
            "play fid=$fid file=${info.fileName} size=${info.fileSize} " +
                "orig302=${info.original?.stream302Url?.isNotBlank()} " +
                "origHost=${info.original?.stream302Url?.let { DiagnosticLog.redact(it).substringAfter("://").substringBefore('/') }} " +
                "rec=${info.recommendedMode}/${info.recommendedResolution} tc=[$tcSummary]"
        )
        info
    }

    suspend fun searchOnlineSubtitles(
        kw: String = "",
        filename: String = "",
        title: String = ""
    ): List<OnlineSubtitleCandidate> = withContext(Dispatchers.IO) {
        val qs = buildList {
            if (kw.isNotBlank()) add("kw=${encode(kw)}")
            if (filename.isNotBlank()) add("filename=${encode(filename)}")
            if (title.isNotBlank()) add("title=${encode(title)}")
        }.joinToString("&")
        val obj = requestJson("GET", "/api/v1/subtitles/online/search?$qs") as? JSONObject
            ?: JSONObject()
        val arr = obj.optJSONArray("items")
            ?: obj.optJSONArray("candidates")
            ?: JSONArray()
        DiagnosticLog.i("api", "subtitle search items=${arr.length()}")
        buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                add(
                    OnlineSubtitleCandidate(
                        url = o.optString("url", ""),
                        name = o.optString("name", ""),
                        ext = o.optString("ext", "srt"),
                        language = o.optString("language", ""),
                        releaseTag = o.optString("release_tag", ""),
                        provider = o.optString("provider", ""),
                        score = o.optDouble("score", 0.0),
                        versionMatch = o.optBoolean("version_match", false)
                    )
                )
            }
        }
    }

    suspend fun adoptOnlineSubtitle(
        candidate: OnlineSubtitleCandidate,
        title: String,
        filename: String
    ): AdoptedSubtitle = withContext(Dispatchers.IO) {
        val body = JSONObject().apply {
            put("url", candidate.url)
            put("subtitle_name", candidate.name)
            put("ext", candidate.ext)
            put("language", candidate.language)
            put("provider", candidate.provider)
            put("title", title)
            put("filename", filename)
        }
        val o = requestJson("POST", "/api/v1/subtitles/online/adopt", body) as? JSONObject
            ?: JSONObject()
        AdoptedSubtitle(
            id = o.optLong("id", 0),
            subtitleName = o.optString("subtitle_name", candidate.name),
            ext = o.optString("ext", candidate.ext),
            language = o.optString("language", candidate.language),
            offsetSec = o.optDouble("offset_sec", 0.0),
            content = o.optString("content", "")
        )
    }

    private fun parseDoubanItems(arr: JSONArray?): List<DoubanItem> {
        if (arr == null) return emptyList()
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.optJSONObject(i) ?: continue
                add(
                    DoubanItem(
                        id = o.optString("id", ""),
                        title = o.optString("title", ""),
                        posterUrl = resolveAbsoluteUrl(o.optString("poster_url", "")),
                        rating = o.optDouble("rating", 0.0),
                        remarks = o.optString("remarks", ""),
                        year = o.optString("year", ""),
                        subtitle = o.optString("subtitle", ""),
                        mediaType = o.optString("media_type", "movie")
                    )
                )
            }
        }
    }

    private fun parseMediaItem(o: JSONObject): MediaItem {
        val epArr = o.optJSONArray("episodes") ?: JSONArray()
        val episodes = buildList {
            for (i in 0 until epArr.length()) {
                val e = epArr.optJSONObject(i) ?: continue
                add(
                    MediaEpisode(
                        id = e.optLong("id", 0),
                        mediaItemId = e.optLong("media_item_id", 0),
                        seasonNum = e.optInt("season_num", 1),
                        episodeNum = e.optInt("episode_num", i + 1),
                        title = e.optString("title", ""),
                        quarkFid = e.optString("quark_fid", ""),
                        fileName = e.optString("file_name", ""),
                        fileSize = e.optLong("file_size", 0)
                    )
                )
            }
        }
        return MediaItem(
            id = o.optLong("id", 0),
            tmdbId = o.optLong("tmdb_id", 0),
            mediaType = o.optString("media_type", "movie"),
            title = o.optString("title", ""),
            originalTitle = o.optString("original_title", ""),
            year = o.optString("year", ""),
            overview = o.optString("overview", ""),
            posterPath = resolveAbsoluteUrl(o.optString("poster_path", "")),
            backdropPath = resolveAbsoluteUrl(o.optString("backdrop_path", "")),
            rating = o.optDouble("rating", 0.0),
            genres = o.optString("genres", ""),
            episodeCount = o.optInt("episode_count", episodes.size),
            episodes = episodes
        )
    }

    private fun parsePlayInfo(o: JSONObject): PlayInfo {
        val origObj = o.optJSONObject("original")
        val orig = origObj?.let {
            val s302 = it.optString("stream_302_url", "")
            val headerObj = it.optJSONObject("direct_headers")
            val headers = linkedMapOf<String, String>()
            if (headerObj != null) {
                headerObj.keys().forEach { key ->
                    val v = headerObj.optString(key, "")
                    if (v.isNotBlank()) headers[key] = v
                }
            }
            OriginalStream(
                url = resolveAbsoluteUrl(it.optString("url", "")),
                stream302Url = resolveAbsoluteUrl(s302),
                webPlayable = it.optBoolean("web_playable", false),
                directUrl = it.optString("direct_url", ""),
                directHeaders = headers,
                directNoCookie = it.optBoolean("direct_no_cookie", true)
            )
        }
        val tcArr = o.optJSONArray("transcodes") ?: JSONArray()
        val transcodes = buildList {
            for (i in 0 until tcArr.length()) {
                val t = tcArr.optJSONObject(i) ?: continue
                add(
                    TranscodeStream(
                        resolution = t.optString("resolution", ""),
                        label = t.optString("label", ""),
                        format = t.optString("format", ""),
                        width = t.optInt("width", 0),
                        height = t.optInt("height", 0),
                        size = t.optLong("size", 0),
                        bitrate = t.optDouble("bitrate", 0.0),
                        url = resolveAbsoluteUrl(t.optString("url", "")),
                        stream302Url = resolveAbsoluteUrl(t.optString("stream_302_url", "")),
                        m3u8Url = resolveAbsoluteUrl(t.optString("m3u8_url", ""))
                    )
                )
            }
        }
        return PlayInfo(
            fileId = o.optString("file_id", ""),
            fileName = o.optString("file_name", ""),
            fileSize = o.optLong("file_size", 0),
            container = o.optString("container", ""),
            recommendedMode = o.optString("recommended_mode", "original"),
            recommendedResolution = o.optString("recommended_resolution", ""),
            original = orig,
            transcodes = transcodes
        )
    }

    private fun parseWatchHistoryItem(o: JSONObject): WatchHistoryItem = WatchHistoryItem(
        id = o.optLong("id", 0),
        mediaKey = o.optString("media_key", ""),
        title = o.optString("title", ""),
        posterPath = resolveAbsoluteUrl(o.optString("poster_path", "")),
        quarkFid = o.optString("quark_fid", ""),
        shareUrl = o.optString("share_url", ""),
        sharePwd = o.optString("share_pwd", ""),
        tmdbId = o.optLong("tmdb_id", 0),
        episodeName = o.optString("episode_name", ""),
        positionSec = o.optDouble("position_sec", 0.0),
        durationSec = o.optDouble("duration_sec", 0.0),
        updatedAt = o.optLong("updated_at", 0),
        shareFid = o.optString("share_fid", "")
    )

    private fun parseSavedPreviewFile(o: JSONObject): SavedPreviewFile = SavedPreviewFile(
        fid = o.optString("fid", ""),
        fileName = o.optString("file_name", ""),
        relPath = o.optString("rel_path", ""),
        size = o.optLong("size", 0L),
        isVideo = o.optBoolean("is_video", true),
        isSubtitle = o.optBoolean("is_subtitle", false)
    )

    private fun parsePreviewSession(o: JSONObject): PreviewSessionInfo {
        val filesArr = o.optJSONArray("files") ?: JSONArray()
        val files = buildList {
            for (i in 0 until filesArr.length()) {
                val f = filesArr.optJSONObject(i) ?: continue
                add(parseSavedPreviewFile(f))
            }
        }
        val mapObj = o.optJSONObject("share_fid_map")
        val shareFidMap = linkedMapOf<String, SavedPreviewFile>()
        if (mapObj != null) {
            mapObj.keys().forEach { key ->
                val f = mapObj.optJSONObject(key)
                if (f != null && key.isNotBlank()) {
                    shareFidMap[key] = parseSavedPreviewFile(f)
                }
            }
        }
        return PreviewSessionInfo(
            id = o.optString("id", ""),
            primaryFid = o.optString("primary_fid", ""),
            fileName = o.optString("file_name", ""),
            mediaType = o.optString("media_type", ""),
            shareUrl = o.optString("share_url", ""),
            sharePwd = o.optString("share_pwd", ""),
            files = files,
            shareFidMap = shareFidMap
        )
    }

    private fun parseCloudSubtitles(arr: JSONArray): List<CloudSubtitle> {
        return buildList {
            for (i in 0 until arr.length()) {
                val s = arr.optJSONObject(i) ?: continue
                add(
                    CloudSubtitle(
                        fid = s.optString("fid", ""),
                        fileName = s.optString("file_name", ""),
                        url = resolveAbsoluteUrl(s.optString("url", ""))
                    )
                )
            }
        }
    }

    private fun requestJson(
        method: String,
        path: String,
        body: JSONObject? = null,
        timeoutSeconds: Long? = null
    ): Any? {
        return requestJsonWithCookies(method, path, body, timeoutSeconds).first
    }

    private fun requestJsonWithCookies(
        method: String,
        path: String,
        body: JSONObject? = null,
        timeoutSeconds: Long? = null
    ): Pair<Any?, List<String>> {
        val base = baseUrl()
        if (base.isBlank()) {
            throw ApiException(0, "no_server", "尚未配置月映服务器地址")
        }
        val url = if (path.startsWith("http")) path else "$base$path"
        val builder = Request.Builder().url(url)
        val token = prefs.authToken
        val cookie = prefs.cookieHeader
        if (token.isNotBlank()) builder.header("Authorization", "Bearer $token")
        if (cookie.isNotBlank()) builder.header("Cookie", cookie)

        when (method.uppercase()) {
            "GET" -> builder.get()
            "DELETE" -> builder.delete(body?.toString()?.toRequestBody(jsonMediaType))
            "POST" -> builder.post((body?.toString() ?: "{}").toRequestBody(jsonMediaType))
            "PUT" -> builder.put((body?.toString() ?: "{}").toRequestBody(jsonMediaType))
            "PATCH" -> builder.patch((body?.toString() ?: "{}").toRequestBody(jsonMediaType))
        }

        val started = System.currentTimeMillis()
        val client = if (timeoutSeconds != null && timeoutSeconds > 0) {
            httpClient.newBuilder()
                .connectTimeout(minOf(10L, timeoutSeconds), TimeUnit.SECONDS)
                .readTimeout(timeoutSeconds, TimeUnit.SECONDS)
                .writeTimeout(minOf(15L, timeoutSeconds), TimeUnit.SECONDS)
                .build()
        } else {
            httpClient
        }
        client.newCall(builder.build()).execute().use { resp ->
            val raw = resp.body?.string().orEmpty()
            val elapsed = System.currentTimeMillis() - started
            val setCookies = resp.headers("Set-Cookie")
            val parsed = runCatching { JSONObject(raw) }.getOrNull()
            DiagnosticLog.i(
                "api",
                "$method ${DiagnosticLog.redact(path)} -> ${resp.code} ${elapsed}ms bytes=${raw.length}"
            )
            if (!resp.isSuccessful) {
                val fallbackCode = nonBlankJsonString(parsed, "err_code")
                    ?: nonBlankJsonString(parsed, "error")
                    ?: "http_error"
                val errCode = nonBlankJsonString(parsed, "errCode") ?: fallbackCode
                val msg = nonBlankJsonString(parsed, "message")
                    ?: "请求失败 (${resp.code})"
                DiagnosticLog.e("api", "$method ${DiagnosticLog.redact(path)} fail $errCode $msg")
                throw ApiException(resp.code, errCode, msg)
            }
            val dataVal = parsed?.opt("data")
            return (dataVal ?: parsed) to setCookies
        }
    }

    private fun mergeCookieHeaders(existing: String, setCookies: List<String>): String {
        val map = linkedMapOf<String, String>()
        existing.split(";").forEach { part ->
            val idx = part.indexOf('=')
            if (idx > 0) {
                map[part.substring(0, idx).trim()] = part.substring(idx + 1).trim()
            }
        }
        setCookies.forEach { raw ->
            val first = raw.substringBefore(';')
            val idx = first.indexOf('=')
            if (idx > 0) {
                map[first.substring(0, idx).trim()] = first.substring(idx + 1).trim()
            }
        }
        return map.entries.joinToString("; ") { "${it.key}=${it.value}" }
    }

    private fun nonBlankJsonString(obj: JSONObject?, key: String): String? {
        if (obj == null || obj.isNull(key)) return null
        return obj.optString(key, "").takeIf { it.isNotBlank() }
    }

    private fun encode(v: String): String = URLEncoder.encode(v, "UTF-8")
}
