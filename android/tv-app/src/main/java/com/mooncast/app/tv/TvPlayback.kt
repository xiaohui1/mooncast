package com.mooncast.app.tv

import android.content.Context
import com.mooncast.app.api.ApiException
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.api.MediaEpisode
import com.mooncast.app.api.MediaItem
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.api.PlayerEpisodeArg
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.api.SearchItem
import com.mooncast.app.api.ShareFileItem
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.player.MoonCastPlayerActivity
import kotlinx.coroutines.CancellationException

internal fun MediaEpisode.toPlayerArg(): PlayerEpisodeArg = PlayerEpisodeArg(
    fid = quarkFid,
    title = title.ifBlank { if (episodeNum > 0) "第${episodeNum}集" else fileName },
    fileName = fileName,
    episodeName = title.ifBlank { fileName }
)

internal fun List<MediaEpisode>.toPlayerArgs(): List<PlayerEpisodeArg> = map { it.toPlayerArg() }

/** 影库条目起播：带选集列表与续播秒数。 */
internal fun playLibraryItem(
    context: Context,
    item: MediaItem,
    episodeIndex: Int,
    resumeSec: Double,
    subtitles: List<CloudSubtitle>
) {
    val eps = item.episodes
    val idx = episodeIndex.coerceIn(0, (eps.size - 1).coerceAtLeast(0))
    val fid = if (eps.isNotEmpty()) eps[idx].quarkFid else ""
    if (fid.isBlank()) return
    MoonCastPlayerActivity.start(
        context,
        PlayerLaunchArgs(
            fid = fid,
            title = item.title,
            mode = "library",
            mediaKey = "lib:${item.id}",
            mediaItemId = item.id,
            posterPath = item.posterPath,
            resumeSec = resumeSec,
            currentIndex = idx,
            episodes = eps.toPlayerArgs(),
            subtitles = subtitles
        )
    )
}

/**
 * 分享里的视频整理成一套目录：只取当前文件所在目录，按文件名排序。
 * 同目录下允许重名条目（不同码率/版本的同名文件是不同资源），不去重，靠每项大小区分。
 */
internal fun pickShareVideos(
    all: List<ShareFileItem>,
    currentName: String = ""
): List<ShareFileItem> {
    val videos = all.filter { it.isVideo }
    if (videos.isEmpty()) return emptyList()
    val dirs = videos.groupBy { it.relPath.substringBeforeLast('/', "") }
    val curDir = dirs.entries
        .firstOrNull { (_, list) ->
            currentName.isNotBlank() && list.any { it.fileName.equals(currentName, ignoreCase = true) }
        }?.key
        ?: dirs.keys.minByOrNull { it.length }
    val picked = dirs[curDir] ?: videos
    return picked.sortedWith(compareBy({ it.fileName }, { it.size }))
}

/**
 * 搜索结果的观看历史/片头片尾统一挂在分享链接上，而不是一次性的 preview session。
 * 这样同一部剧再次搜索播放不会产生多条历史记录，也能复用已经设置的片头片尾。
 */
private fun stableShareMediaKey(shareUrl: String, sessionId: String): String {
    val url = shareUrl.trim()
    return if (url.isNotBlank()) "share:$url" else "preview:$sessionId"
}

/** 搜片结果：preview/prepare 后秒进播放器，并把整套目录（分享里的所有视频）带过去。 */
internal suspend fun playSearchItem(context: Context, api: MoonCastApiClient, item: SearchItem) {
    // 先取目录判断剧集/电影，避免把多集剧集按 movie 建会话。
    val inspected = runCatching { api.inspectShare(item.url, item.password, timeoutSeconds = 60L) }
        .getOrNull().orEmpty()
    val initialVideos = pickShareVideos(inspected)
    val prepared = api.preparePreview(
        shareUrl = item.url,
        sharePwd = item.password,
        titleHint = item.title,
        mediaType = if (initialVideos.size > 1) "tv" else "movie",
        timeoutSeconds = 90L
    )
    // 不靠播放器事后补目录：先取分享里的文件列表，起播就带着选集，HUD「选集」能直接展开
    val videos = pickShareVideos(inspected, prepared.fileName)
    var currentIndex = 0
    var episodes: List<PlayerEpisodeArg> = emptyList()
    if (videos.size > 1) {
        episodes = videos.map { sf ->
            val isCurrent = prepared.fileName.isNotBlank() &&
                sf.fileName.equals(prepared.fileName, ignoreCase = true)
            PlayerEpisodeArg(
                fid = if (isCurrent) prepared.primaryFid else "",
                title = sf.fileName,
                fileName = sf.fileName,
                episodeName = sf.fileName,
                shareFid = sf.fid
            )
        }
        currentIndex = episodes.indexOfFirst { it.fid.isNotBlank() }
        if (currentIndex < 0) {
            // 文件名对不上时退而求其次：第一条挂当前 fid，避免选集里没有可播项
            currentIndex = 0
            episodes = episodes.toMutableList().also {
                it[0] = it[0].copy(fid = prepared.primaryFid)
            }
        }
    }
    MoonCastPlayerActivity.start(
        context,
        PlayerLaunchArgs(
            fid = prepared.primaryFid,
            title = item.title.ifBlank { prepared.fileName },
            mode = "preview",
            mediaKey = stableShareMediaKey(item.url, prepared.sessionId),
            sessionId = prepared.sessionId,
            resumeSec = 0.0,
            currentIndex = currentIndex,
            episodes = episodes,
            subtitles = prepared.subtitles,
            shareUrl = item.url,
            sharePwd = item.password
        )
    )
}

/** 搜片结果里在目录中挑好文件后起播：按所选文件 prepare，并把整套目录一起交给播放器。 */
internal suspend fun playSearchFile(
    context: Context,
    api: MoonCastApiClient,
    item: SearchItem,
    chosen: ShareFileItem,
    videos: List<ShareFileItem>
) {
    val prepared = api.preparePreview(
        shareUrl = item.url,
        sharePwd = item.password,
        titleHint = item.title,
        mediaType = if (videos.size > 1) "tv" else "movie",
        fileIds = listOf(chosen.fid),
        timeoutSeconds = 90L
    )
    // 同名文件可能是不同清晰度，必须按分享 FID 定位当前项，不能只按文件名。
    val idx = videos.indexOfFirst { it.fid == chosen.fid }.coerceAtLeast(0)
    val episodes = videos.mapIndexed { index, sf ->
        PlayerEpisodeArg(
            fid = if (index == idx) prepared.primaryFid else "",
            title = sf.fileName,
            fileName = sf.fileName,
            episodeName = sf.fileName,
            shareFid = sf.fid
        )
    }
    MoonCastPlayerActivity.start(
        context,
        PlayerLaunchArgs(
            fid = prepared.primaryFid,
            title = item.title.ifBlank { chosen.fileName },
            mode = "preview",
            mediaKey = stableShareMediaKey(item.url, prepared.sessionId),
            sessionId = prepared.sessionId,
            resumeSec = 0.0,
            currentIndex = idx,
            episodes = episodes,
            subtitles = prepared.subtitles,
            shareUrl = item.url,
            sharePwd = item.password
        )
    )
}

private val TV_VIDEO_EXT_RE = Regex("\\.(mp4|mkv|avi|ts|mov|webm|flv|m2ts|wmv|rmvb)$", RegexOption.IGNORE_CASE)
private val TV_EP_NUM_RE = Regex("(?:S\\d{1,2}E|EP?|第\\s*|\\b)(\\d{1,3})(?:\\s*集|\\b|\\.|_)", RegexOption.IGNORE_CASE)

private fun normTvEpisodeName(raw: String): String =
    raw.trim()
        .replace(Regex("^P\\d+\\s*·\\s*", RegexOption.IGNORE_CASE), "")
        .replace(TV_VIDEO_EXT_RE, "")
        .replace(Regex("[\\s._-]+"), "")
        .lowercase()

private fun extractTvEpisodeNum(raw: String): Int? {
    val n = TV_EP_NUM_RE.find(raw.trim())?.groupValues?.getOrNull(1)?.toIntOrNull() ?: return null
    return n.takeIf { it in 1..1999 }
}

private fun pickShareVideosForHistory(
    all: List<ShareFileItem>,
    shareFid: String,
    playFileName: String,
    episodeName: String
): List<ShareFileItem> {
    val videos = all.filter { it.isVideo }
    if (videos.isEmpty()) return emptyList()
    if (shareFid.isNotBlank()) {
        val hit = videos.firstOrNull { it.fid == shareFid }
        if (hit != null) {
            val dir = hit.relPath.substringBeforeLast('/', "")
            val sameDir = videos.filter { it.relPath.substringBeforeLast('/', "") == dir }
            if (sameDir.isNotEmpty()) {
                return sameDir.sortedWith(compareBy({ it.fileName }, { it.size }))
            }
        }
    }
    val epNum = extractTvEpisodeNum(episodeName)
    if (epNum != null) {
        val hit = videos.firstOrNull { extractTvEpisodeNum(it.fileName) == epNum }
        if (hit != null) {
            val dir = hit.relPath.substringBeforeLast('/', "")
            val sameDir = videos.filter { it.relPath.substringBeforeLast('/', "") == dir }
            if (sameDir.isNotEmpty()) {
                return sameDir.sortedWith(compareBy({ it.fileName }, { it.size }))
            }
        }
    }
    return pickShareVideos(all, playFileName.ifBlank { episodeName })
}

private fun findMatchedTvShareIndex(
    files: List<ShareFileItem>,
    targetShareFid: String,
    activeFid: String,
    fidForShareFid: (String) -> String,
    playFileName: String,
    episodeName: String
): Int {
    if (files.isEmpty()) return -1
    if (targetShareFid.isNotBlank()) {
        val byShareFid = files.indexOfFirst { it.fid == targetShareFid }
        if (byShareFid >= 0) return byShareFid
    }
    if (activeFid.isNotBlank()) {
        val byMappedFid = files.indexOfFirst { fidForShareFid(it.fid) == activeFid }
        if (byMappedFid >= 0) return byMappedFid
    }
    if (playFileName.isNotBlank()) {
        val byPlayName = files.indexOfFirst { it.fileName.equals(playFileName, ignoreCase = true) }
        if (byPlayName >= 0) return byPlayName
    }
    if (episodeName.isNotBlank()) {
        val byEpExact = files.indexOfFirst { it.fileName.equals(episodeName, ignoreCase = true) }
        if (byEpExact >= 0) return byEpExact
        val normEp = normTvEpisodeName(episodeName)
        if (normEp.isNotBlank()) {
            val byEpNorm = files.indexOfFirst { normTvEpisodeName(it.fileName) == normEp }
            if (byEpNorm >= 0) return byEpNorm
        }
    }
    if (playFileName.isNotBlank()) {
        val normPlay = normTvEpisodeName(playFileName)
        if (normPlay.isNotBlank()) {
            val byPlayNorm = files.indexOfFirst { normTvEpisodeName(it.fileName) == normPlay }
            if (byPlayNorm >= 0) return byPlayNorm
        }
    }
    val epNum = extractTvEpisodeNum(episodeName) ?: extractTvEpisodeNum(playFileName)
    if (epNum != null) {
        val byEpNum = files.indexOfFirst { extractTvEpisodeNum(it.fileName) == epNum }
        if (byEpNum >= 0) return byEpNum
    }
    return -1
}

private fun findMatchedTvLibraryEpisodeIndex(
    episodes: List<MediaEpisode>,
    activeFid: String,
    episodeName: String
): Int {
    if (episodes.isEmpty()) return 0
    if (activeFid.isNotBlank()) {
        val byFid = episodes.indexOfFirst { it.quarkFid == activeFid }
        if (byFid >= 0) return byFid
    }
    if (episodeName.isNotBlank()) {
        val byName = episodes.indexOfFirst {
            it.title.equals(episodeName, ignoreCase = true) ||
                it.fileName.equals(episodeName, ignoreCase = true)
        }
        if (byName >= 0) return byName
        val norm = normTvEpisodeName(episodeName)
        if (norm.isNotBlank()) {
            val byNorm = episodes.indexOfFirst {
                normTvEpisodeName(it.title) == norm || normTvEpisodeName(it.fileName) == norm
            }
            if (byNorm >= 0) return byNorm
        }
    }
    return 0
}

/** 继续观看：影库走详情选集，非影库优先走 /api/v1/history/resume，失败兜底 preparePreview。 */
internal suspend fun resumeHistory(context: Context, api: MoonCastApiClient, history: WatchHistoryItem) {
    val libId = Regex("^(?:lib|library):(\\d+)$").find(history.mediaKey)
        ?.groupValues?.getOrNull(1)?.toLongOrNull()
    if (libId != null && libId > 0) {
        val item = runCatching { api.getLibraryItem(libId) }.getOrNull()
        val subs = runCatching { api.getLibrarySubtitles(libId) }.getOrNull().orEmpty()
        if (item != null && item.episodes.isNotEmpty()) {
            val idx = findMatchedTvLibraryEpisodeIndex(item.episodes, history.quarkFid, history.episodeName)
            playLibraryItem(context, item, idx, history.positionSec, subs)
            return
        }
    }

    val inferredShareUrl = history.mediaKey.removePrefix("share:").takeIf {
        history.mediaKey.startsWith("share:")
    }.orEmpty()
    val fallbackShareUrl = history.shareUrl.ifBlank { inferredShareUrl }

    if (fallbackShareUrl.isNotBlank() || (history.id > 0L && libId == null)) {
        if (history.id > 0L) {
            val resumeRes = try {
                api.resumeHistory(history.id, clientType = "android_tv")
            } catch (err: Throwable) {
                if (err is CancellationException) throw err
                if (err is ApiException && (err.statusCode == 410 || err.statusCode == 401)) throw err
                null
            }
            if (resumeRes != null) {
                if (resumeRes.libraryItemId > 0L) {
                    val item = runCatching { api.getLibraryItem(resumeRes.libraryItemId) }.getOrNull()
                    val subs = runCatching { api.getLibrarySubtitles(resumeRes.libraryItemId) }
                        .getOrNull().orEmpty()
                    if (item != null && item.episodes.isNotEmpty()) {
                        val effHist = resumeRes.history ?: history
                        val activeFid = resumeRes.play?.fileId?.ifBlank { effHist.quarkFid } ?: effHist.quarkFid
                        val epName = effHist.episodeName.ifBlank { history.episodeName }
                        val posSec = effHist.positionSec.takeIf { it > 0.0 } ?: history.positionSec
                        val idx = findMatchedTvLibraryEpisodeIndex(item.episodes, activeFid, epName)
                        playLibraryItem(context, item, idx, posSec, subs)
                        return
                    }
                }
                val effHistory = resumeRes.history ?: history
                val effShareUrl = effHistory.shareUrl
                    .ifBlank { resumeRes.session?.shareUrl.orEmpty() }
                    .ifBlank { fallbackShareUrl }
                val effSharePwd = effHistory.sharePwd
                    .ifBlank { resumeRes.session?.sharePwd.orEmpty() }
                    .ifBlank { history.sharePwd }
                val effShareFid = effHistory.shareFid.ifBlank { history.shareFid }
                val effEpisodeName = effHistory.episodeName.ifBlank { history.episodeName }
                val effPositionSec = effHistory.positionSec.takeIf { it > 0.0 } ?: history.positionSec
                val sessionId = resumeRes.session?.id.orEmpty()
                val activeFid = resumeRes.play?.fileId
                    ?.ifBlank { resumeRes.session?.primaryFid.orEmpty() }
                    ?.ifBlank { effHistory.quarkFid }
                    ?.ifBlank { history.quarkFid }
                    ?: effHistory.quarkFid.ifBlank { history.quarkFid }
                val playFileName = resumeRes.play?.fileName
                    ?.ifBlank { resumeRes.session?.fileName.orEmpty() }
                    ?: resumeRes.session?.fileName.orEmpty()

                val inspected = if (effShareUrl.isNotBlank()) {
                    runCatching { api.inspectShare(effShareUrl, effSharePwd, timeoutSeconds = 60L) }
                        .getOrNull().orEmpty()
                } else {
                    emptyList()
                }
                val shareVideos = pickShareVideosForHistory(
                    all = inspected,
                    shareFid = effShareFid,
                    playFileName = playFileName,
                    episodeName = effEpisodeName
                )
                val shareFidMap = resumeRes.session?.shareFidMap.orEmpty()
                val sessionVideos = resumeRes.session?.files.orEmpty().filter { it.isVideo }

                var curIdx = 0
                val eps: List<PlayerEpisodeArg> = if (shareVideos.isNotEmpty()) {
                    val matchedIdx = findMatchedTvShareIndex(
                        files = shareVideos,
                        targetShareFid = effShareFid,
                        activeFid = activeFid,
                        fidForShareFid = { sfid -> shareFidMap[sfid]?.fid.orEmpty() },
                        playFileName = playFileName,
                        episodeName = effEpisodeName
                    )
                    curIdx = matchedIdx.coerceAtLeast(0)
                    shareVideos.mapIndexed { idx, sf ->
                        val mappedFid = shareFidMap[sf.fid]?.fid.orEmpty()
                        PlayerEpisodeArg(
                            fid = if (idx == matchedIdx && activeFid.isNotBlank()) activeFid else mappedFid,
                            title = sf.fileName,
                            fileName = sf.fileName,
                            episodeName = sf.fileName,
                            shareFid = sf.fid
                        )
                    }
                } else if (sessionVideos.isNotEmpty()) {
                    val reverseMap = shareFidMap.entries.associate { (sfid, saved) -> saved.fid to sfid }
                    val matchedIdx = sessionVideos.indexOfFirst { it.fid == activeFid }
                        .takeIf { it >= 0 }
                        ?: sessionVideos.indexOfFirst {
                            playFileName.isNotBlank() && it.fileName.equals(playFileName, ignoreCase = true)
                        }.takeIf { it >= 0 }
                        ?: sessionVideos.indexOfFirst {
                            effEpisodeName.isNotBlank() &&
                                it.fileName.equals(effEpisodeName, ignoreCase = true)
                        }
                    curIdx = matchedIdx.coerceAtLeast(0)
                    sessionVideos.mapIndexed { idx, sf ->
                        PlayerEpisodeArg(
                            fid = sf.fid,
                            title = sf.fileName,
                            fileName = sf.fileName,
                            episodeName = sf.fileName,
                            shareFid = reverseMap[sf.fid].orEmpty()
                                .ifBlank { if (idx == matchedIdx) effShareFid else "" }
                        )
                    }
                } else {
                    emptyList()
                }

                if (activeFid.isNotBlank() || eps.isNotEmpty()) {
                    val launchMode = if (sessionId.isNotBlank() || effShareUrl.isNotBlank()) "preview" else "library"
                    MoonCastPlayerActivity.start(
                        context,
                        PlayerLaunchArgs(
                            fid = activeFid,
                            title = effHistory.title.ifBlank { history.title },
                            mode = launchMode,
                            mediaKey = effHistory.mediaKey.ifBlank { history.mediaKey },
                            sessionId = sessionId,
                            posterPath = effHistory.posterPath.ifBlank { history.posterPath },
                            resumeSec = effPositionSec,
                            currentIndex = curIdx,
                            episodes = eps,
                            subtitles = resumeRes.subtitles,
                            shareUrl = effShareUrl,
                            sharePwd = effSharePwd
                        )
                    )
                    return
                }
            }
        }

        if (fallbackShareUrl.isNotBlank()) {
            val inspected = runCatching { api.inspectShare(fallbackShareUrl, history.sharePwd, timeoutSeconds = 60L) }
                .getOrNull().orEmpty()
            val shareFiles = pickShareVideosForHistory(
                all = inspected,
                shareFid = history.shareFid,
                playFileName = "",
                episodeName = history.episodeName
            )
            val preMatchedIdx = findMatchedTvShareIndex(
                files = shareFiles,
                targetShareFid = history.shareFid,
                activeFid = "",
                fidForShareFid = { "" },
                playFileName = "",
                episodeName = history.episodeName
            )
            val targetShareFid = history.shareFid.takeIf { it.isNotBlank() }
                ?: shareFiles.getOrNull(preMatchedIdx)?.fid.orEmpty()
            val prepared = api.preparePreview(
                shareUrl = fallbackShareUrl,
                sharePwd = history.sharePwd,
                titleHint = history.title,
                mediaType = if (shareFiles.size > 1) "tv" else "movie",
                fileIds = listOfNotNull(targetShareFid.takeIf { it.isNotBlank() }),
                timeoutSeconds = 90L
            )
            val activeFid = prepared.primaryFid.ifBlank { history.quarkFid }
            val matchedIdx = findMatchedTvShareIndex(
                files = shareFiles,
                targetShareFid = targetShareFid,
                activeFid = activeFid,
                fidForShareFid = { "" },
                playFileName = prepared.fileName,
                episodeName = history.episodeName
            )
            val curIdx = matchedIdx.coerceAtLeast(0)
            val eps = if (shareFiles.isNotEmpty()) {
                shareFiles.mapIndexed { idx, sf ->
                    val isMatched = if (matchedIdx >= 0) {
                        idx == matchedIdx
                    } else if (prepared.fileName.isNotBlank()) {
                        sf.fileName == prepared.fileName
                    } else {
                        sf.fileName == history.episodeName
                    }
                    PlayerEpisodeArg(
                        fid = if (isMatched) activeFid else "",
                        title = sf.fileName,
                        fileName = sf.fileName,
                        episodeName = sf.fileName,
                        shareFid = sf.fid
                    )
                }
            } else {
                emptyList()
            }
            MoonCastPlayerActivity.start(
                context,
                PlayerLaunchArgs(
                    fid = activeFid,
                    title = history.title,
                    mode = "preview",
                    mediaKey = history.mediaKey,
                    sessionId = prepared.sessionId,
                    posterPath = history.posterPath,
                    resumeSec = history.positionSec,
                    currentIndex = curIdx,
                    episodes = eps,
                    subtitles = prepared.subtitles,
                    shareUrl = fallbackShareUrl,
                    sharePwd = history.sharePwd
                )
            )
            return
        }
    }

    if (history.quarkFid.isBlank()) return
    MoonCastPlayerActivity.start(
        context,
        PlayerLaunchArgs(
            fid = history.quarkFid,
            title = history.title,
            mode = "library",
            mediaKey = history.mediaKey,
            posterPath = history.posterPath,
            resumeSec = history.positionSec
        )
    )
}
