package com.mooncast.app.tv

import android.content.Context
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
            mediaKey = "preview:${prepared.sessionId}",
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
            mediaKey = "preview:${prepared.sessionId}",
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

/** 继续观看：影库走详情选集，预览走分享链重新 prepare。 */
internal suspend fun resumeHistory(context: Context, api: MoonCastApiClient, history: WatchHistoryItem) {
    val libId = Regex("^(?:lib|library):(\\d+)$").find(history.mediaKey)
        ?.groupValues?.getOrNull(1)?.toLongOrNull()
    if (libId != null && libId > 0) {
        val item = runCatching { api.getLibraryItem(libId) }.getOrNull()
        val subs = runCatching { api.getLibrarySubtitles(libId) }.getOrNull().orEmpty()
        if (item != null && item.episodes.isNotEmpty()) {
            val idx = item.episodes.indexOfFirst { it.quarkFid == history.quarkFid }
                .takeIf { it >= 0 } ?: 0
            playLibraryItem(context, item, idx, history.positionSec, subs)
            return
        }
    }
    if (history.shareUrl.isNotBlank()) {
        val prepared = api.preparePreview(
            shareUrl = history.shareUrl,
            sharePwd = history.sharePwd,
            titleHint = history.title
        )
        val shareFiles = runCatching { api.inspectShare(history.shareUrl, history.sharePwd) }
            .getOrNull().orEmpty().filter { it.isVideo }
        val activeFid = prepared.primaryFid.ifBlank { history.quarkFid }
        val eps = if (shareFiles.isNotEmpty()) {
            shareFiles.map { sf ->
                val isPreparedFile = if (prepared.fileName.isNotBlank()) {
                    sf.fileName == prepared.fileName
                } else {
                    sf.fileName == history.episodeName
                }
                PlayerEpisodeArg(
                    fid = if (isPreparedFile) activeFid else "",
                    title = sf.fileName,
                    fileName = sf.fileName,
                    episodeName = sf.fileName,
                    shareFid = sf.fid
                )
            }
        } else {
            emptyList()
        }
        val curIdx = eps.indexOfFirst { it.fid.isNotBlank() }.coerceAtLeast(0)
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
                shareUrl = history.shareUrl,
                sharePwd = history.sharePwd
            )
        )
        return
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
