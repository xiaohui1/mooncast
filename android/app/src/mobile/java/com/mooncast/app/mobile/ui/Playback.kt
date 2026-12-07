package com.mooncast.app.mobile.ui

import android.content.Context
import com.mooncast.app.api.MediaEpisode
import com.mooncast.app.api.MediaItem
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.api.PlayerEpisodeArg
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.api.SearchItem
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
    subtitles: List<com.mooncast.app.api.CloudSubtitle>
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

/** 搜片结果：preview/prepare 后秒进播放器。 */
internal suspend fun playSearchItem(context: Context, api: MoonCastApiClient, item: SearchItem) {
    val prepared = api.preparePreview(
        shareUrl = item.url,
        sharePwd = item.password,
        titleHint = item.title,
        mediaType = "movie"
    )
    MoonCastPlayerActivity.start(
        context,
        PlayerLaunchArgs(
            fid = prepared.primaryFid,
            title = item.title.ifBlank { prepared.fileName },
            mode = "preview",
            mediaKey = "preview:${prepared.sessionId}",
            sessionId = prepared.sessionId,
            resumeSec = 0.0,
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
