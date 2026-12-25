package com.mooncast.app.api

import java.io.Serializable

data class UserMe(
    val authenticated: Boolean,
    val id: Long = 0,
    val username: String = "",
    val displayName: String = "",
    val role: String = "guest",
    val token: String = ""
)

/**
 * TV 扫码登录开局结果。
 *
 * 字段 [token] 实际存放后端返回的 `code`（不是 JWT）。
 * Go 接口：`POST /api/v1/auth/tv-qr/start` → `data.{code, expires_in}`。
 */
data class TvQrStartResult(
    val token: String,
    val qrUrl: String,
    val qrImage: String = "",
    val expiresIn: Int = 300
)

data class TvQrPollResult(
    val status: String, // waiting | confirmed | expired
    val token: String = "",
    val username: String = "",
    val displayName: String = "",
    val message: String = ""
)

data class DoubanTab(
    val id: String,
    val name: String
)

data class DoubanItem(
    val id: String,
    val title: String,
    val posterUrl: String,
    val rating: Double,
    val remarks: String,
    val year: String,
    val subtitle: String,
    val mediaType: String
)

data class DoubanHome(
    val tabs: List<DoubanTab>,
    val activeTab: String,
    val items: List<DoubanItem>
)

data class MediaEpisode(
    val id: Long,
    val mediaItemId: Long,
    val seasonNum: Int,
    val episodeNum: Int,
    val title: String,
    val quarkFid: String,
    val fileName: String,
    val fileSize: Long
) : Serializable

data class MediaItem(
    val id: Long,
    val tmdbId: Long,
    val mediaType: String,
    val title: String,
    val originalTitle: String,
    val year: String,
    val overview: String,
    val posterPath: String,
    val backdropPath: String,
    val rating: Double,
    val genres: String,
    val episodeCount: Int,
    val episodes: List<MediaEpisode>
) : Serializable

data class SkipMarks(
    val mediaKey: String = "",
    val introSec: Double = 0.0,
    val outroSec: Double = 0.0
)

data class WatchHistoryItem(
    val id: Long,
    val mediaKey: String,
    val title: String,
    val posterPath: String,
    val quarkFid: String,
    val shareUrl: String,
    val sharePwd: String,
    val tmdbId: Long,
    val episodeName: String,
    val positionSec: Double,
    val durationSec: Double,
    val updatedAt: Long,
    val shareFid: String = ""
)

data class SearchItem(
    val url: String,
    val password: String,
    val title: String,
    val source: String,
    val datetime: String,
    val tags: List<String>,
    val score: Double,
    val verified: Boolean
)

data class OriginalStream(
    val url: String,
    val stream302Url: String,
    val webPlayable: Boolean,
    val directUrl: String = "",
    val directHeaders: Map<String, String> = emptyMap(),
    val directNoCookie: Boolean = true
) : Serializable

data class TranscodeStream(
    val resolution: String,
    val label: String,
    val format: String,
    val width: Int,
    val height: Int,
    val size: Long,
    val bitrate: Double,
    val url: String,
    val stream302Url: String,
    val m3u8Url: String
) : Serializable

data class PlayInfo(
    val fileId: String,
    val fileName: String,
    val fileSize: Long,
    val container: String,
    val recommendedMode: String,
    val recommendedResolution: String,
    val original: OriginalStream?,
    val transcodes: List<TranscodeStream>
) : Serializable

data class CloudSubtitle(
    val fid: String,
    val fileName: String,
    val url: String
) : Serializable

data class OnlineSubtitleCandidate(
    val url: String,
    val name: String,
    val ext: String,
    val language: String,
    val releaseTag: String,
    val provider: String,
    val score: Double,
    val versionMatch: Boolean
)

data class AdoptedSubtitle(
    val id: Long,
    val subtitleName: String,
    val ext: String,
    val language: String,
    val offsetSec: Double,
    val content: String
)

data class PlayerEpisodeArg(
    val fid: String,
    val title: String,
    val fileName: String = "",
    val episodeName: String = "",
    val episodeId: Long = 0L,
    val shareFid: String = ""
) : Serializable

data class ShareFileItem(
    val fid: String,
    val fileName: String,
    val relPath: String,
    val size: Long,
    val isVideo: Boolean,
    val isSubtitle: Boolean
)

data class PlayerLaunchArgs(
    val fid: String,
    val title: String,
    val mode: String = "library", // library | preview | room
    val mediaKey: String = "",
    val mediaItemId: Long = 0L,
    val sessionId: String = "",
    val roomId: String = "",
    val episodeId: Long = 0L,
    val isHost: Boolean = false,
    val allowMemberControl: Boolean = true,
    val currentUserId: Long = 0L,
    val posterPath: String = "",
    val resumeSec: Double = 0.0,
    val currentIndex: Int = 0,
    val episodes: List<PlayerEpisodeArg> = emptyList(),
    val subtitles: List<CloudSubtitle> = emptyList(),
    val shareUrl: String = "",
    val sharePwd: String = ""
) : Serializable

data class PreparePreviewResult(
    val sessionId: String,
    val primaryFid: String,
    val fileName: String,
    val mediaType: String,
    val play: PlayInfo,
    val subtitles: List<CloudSubtitle>
)

data class SavedPreviewFile(
    val fid: String,
    val fileName: String,
    val relPath: String = "",
    val size: Long = 0L,
    val isVideo: Boolean = true,
    val isSubtitle: Boolean = false
)

data class PreviewSessionInfo(
    val id: String,
    val primaryFid: String = "",
    val fileName: String = "",
    val mediaType: String = "",
    val shareUrl: String = "",
    val sharePwd: String = "",
    val files: List<SavedPreviewFile> = emptyList(),
    val shareFidMap: Map<String, SavedPreviewFile> = emptyMap()
)

data class ResumeHistoryResponse(
    val mode: String,
    val history: WatchHistoryItem? = null,
    val play: PlayInfo? = null,
    val session: PreviewSessionInfo? = null,
    val subtitles: List<CloudSubtitle> = emptyList(),
    val libraryItemId: Long = 0L
)
