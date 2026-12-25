package com.mooncast.app.player

import android.app.PictureInPictureParams
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Rational
import android.view.KeyEvent
import android.view.View
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.TextView
import android.widget.Toast
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.ActivityResultLauncher
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.BuildConfig
import com.mooncast.app.R
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.debug.DiagnosticLog
import com.mooncast.app.api.MoonCastApiClient
import com.mooncast.app.api.OnlineSubtitleCandidate
import com.mooncast.app.api.PlayInfo
import com.mooncast.app.api.PlayerEpisodeArg
import com.mooncast.app.api.PlayerLaunchArgs
import com.mooncast.app.api.TranscodeStream
import com.mooncast.app.data.PrefsStore
import com.mooncast.player.DecodeMode
import com.mooncast.player.ExternalSubSource
import com.mooncast.player.MediaInfoSnapshot
import com.mooncast.player.PlayerConfig
import com.mooncast.player.PlayerEngine
import com.mooncast.player.PlayerEngineListener
import com.mooncast.player.PlayerKernel
import com.mooncast.player.TrackItem
import com.mooncast.player.TrackKind
import com.mooncast.player.VideoSizeInfo
import com.mooncast.player.cast.DlnaCastHelper
import com.mooncast.player.engine.DolbyVisionCapability
import com.mooncast.player.engine.DolbyVisionPolicy
import com.mooncast.player.engine.ExoEngine
import com.mooncast.player.engine.LocalMultiThreadProxy
import com.mooncast.player.engine.MpvEngine
import com.mooncast.app.room.RoomSyncManager
import com.mooncast.player.engine.PlayerHttp
import com.mooncast.player.engine.ResolvedStream
import com.mooncast.player.engine.StreamRedirectResolver
import com.mooncast.player.track.TrackFormatter
import com.mooncast.player.ui.BasePlayerController
import com.mooncast.player.ui.EpisodeItem
import com.mooncast.player.ui.EpisodeSheet
import com.mooncast.player.ui.MobileVodController
import com.mooncast.player.ui.TrackBottomSheet
import com.mooncast.player.ui.TvVodController
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.io.File

/**
 * 月映播放页：组装独立 `:player` 与月映 REST。
 *
 * 302 鉴权红线：URL 含 `/api/v1/stream/302/` 且带 `token=` 时，
 * 禁止附加 Authorization / Cookie，避免跳到夸克 CDN 时泄凭证。
 *
 * HUD 的 [PlayerEngine.listener] 会被控制器占用，因此 bind 之后再包一层，
 * 音轨偏好、选集与播完切集等业务逻辑层。
 */
class MoonCastPlayerActivity : AppCompatActivity(), BasePlayerController.Callbacks {

    private lateinit var prefs: PrefsStore
    private lateinit var api: MoonCastApiClient
    private lateinit var launchArgs: PlayerLaunchArgs

    private lateinit var videoContainer: FrameLayout
    private lateinit var hudContainer: FrameLayout

    private var engine: PlayerEngine? = null
    private var engineSwitching = false
    private var hud: BasePlayerController? = null
    private var tvHud: TvVodController? = null
    private val caster by lazy { DlnaCastHelper(this) }

    private var playInfo: PlayInfo? = null
    private var currentFid: String = ""
    private var currentTitle: String = ""
    private var currentEpisodeName: String = ""
    private var currentIndex: Int = 0
    private var currentStreamUrl: String = ""
    private var currentQualityKey: String = "original"
    private var currentDirectHeaders: Map<String, String> = emptyMap()
    private var playViaLocalProxy: Boolean = false
    private var retriedCurrentStream = false
    private var decoderFallbackToMpvTried = false
    private var decoderFallbackToSoftTried = false
    private var pendingSeekMs: Long = 0L
    private var appliedAutoAudioPref = false
    private var pendingSelectTrack: TrackItem? = null

    private val externalSubs = mutableListOf<ExternalSubSource>()
    private var currentTracks: List<TrackItem> = emptyList()

    private val uiHandler = Handler(Looper.getMainLooper())

    private var historyJob: Job? = null
    private var heartbeatJob: Job? = null
    private var episodeLoadJob: Job? = null
    private var streamLoadJob: Job? = null
    private var episodeLoadGen: Long = 0L
    private var streamLoadGen: Long = 0L
    private var switchToast: Toast? = null
    private var roomSync: RoomSyncManager? = null
    private var roomMonitorJob: Job? = null
    private var roomBuffering: Boolean = false
    private var roomCatchingUp: Boolean = false
    private var roomLastPlaying: Boolean? = null
    private var roomRemoteSwitching: Boolean = false
    private var historySavedOnExit: Boolean = false
    private var roomHudView: TextView? = null
    private var roomMemberLabel: String = "1/5"
    private var dvAutoSwitched = false
    private val episodeList = mutableListOf<PlayerEpisodeArg>()
    private var activeSessionId: String = ""
    private var previewDestroyedSent: Boolean = false
    private var exitInProgress: Boolean = false

    private var skipIntroSec: Double = 0.0
    private var skipOutroSec: Double = 0.0
    private var skipMarksRevision: Long = 0L
    private var skipMarksJob: Job? = null
    private var skipIntroSkippedKey: String = ""
    private var skipOutroSkippedKey: String = ""

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            window.colorMode = ActivityInfo.COLOR_MODE_HDR
        }
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            window.attributes.layoutInDisplayCutoutMode =
                WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }
        enterImmersiveMode()

        prefs = PrefsStore(this)
        api = MoonCastApiClient(prefs)

        @Suppress("DEPRECATION")
        launchArgs = (intent.getSerializableExtra(EXTRA_ARGS) as? PlayerLaunchArgs)
            ?: PlayerLaunchArgs(
                fid = intent.getStringExtra(EXTRA_FID).orEmpty(),
                title = intent.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { "月映播放" }
            )

        currentFid = launchArgs.fid
        currentTitle = launchArgs.title
        episodeList.clear()
        episodeList.addAll(launchArgs.episodes)
        activeSessionId = launchArgs.sessionId
        currentIndex = launchArgs.currentIndex
        currentEpisodeName = episodeList.getOrNull(currentIndex)?.episodeName
            ?: episodeList.getOrNull(currentIndex)?.title.orEmpty()
        pendingSeekMs = (launchArgs.resumeSec * 1000.0).toLong().coerceAtLeast(0L)
        externalSubs += launchArgs.subtitles.map { subToExternal(it) }

        setContentView(R.layout.activity_mooncast_player)
        videoContainer = findViewById(R.id.video_container)
        hudContainer = findViewById(R.id.hud_container)

        inflateHud()
        attachRoomHudIfNeeded()
        val hintName = episodeList.getOrNull(currentIndex)?.fileName
            ?: playInfo?.fileName.orEmpty()
        val kernel = selectPlaybackKernel(hintName, launchArgs.title)
        initEngine(kernel)
        loadSkipMarks()
        if (launchArgs.mode == "room" && launchArgs.roomId.isNotBlank()) {
            startRoomSync()
        }
        LocalMultiThreadProxy.onSpeed = { bps ->
            runOnUiThread { engine?.listener?.onNetworkSpeed(bps) }
        }
        setupBackHandling()
        backfillShareEpisodesIfNeeded()
        loadEpisodeAt(currentIndex, pendingSeekMs, isExplicitSwitch = false)
        startBackgroundJobs()
    }

    private fun enterImmersiveMode() {
        WindowCompat.setDecorFitsSystemWindows(window, false)
        val controller = WindowInsetsControllerCompat(window, window.decorView)
        controller.systemBarsBehavior =
            WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
        controller.hide(WindowInsetsCompat.Type.systemBars())
    }

    private fun inflateHud() {
        if (BuildConfig.IS_TV) {
            val tv = TvVodController(this, hudContainer)
            hud = tv
            tvHud = tv
        } else {
            hud = MobileVodController(this, hudContainer)
        }
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
    }

    private fun applyWindowColorMode(kernel: PlayerKernel) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val useHdr = kernel == PlayerKernel.EXO ||
                prefs.colorToneMode == com.mooncast.player.ColorToneMode.CINEMA
            window.colorMode = if (useHdr) {
                ActivityInfo.COLOR_MODE_HDR
            } else {
                ActivityInfo.COLOR_MODE_DEFAULT
            }
        }
    }

    private fun currentConfig(kernel: PlayerKernel): PlayerConfig = PlayerConfig(
        kernel = kernel,
        decodeMode = prefs.decodeMode,
        aspectMode = prefs.aspectMode,
        speed = prefs.playbackSpeed,
        hdmiPassthrough = prefs.hdmiPassthrough,
        subtitleTextSizeSp = prefs.subtitleTextSizeSp,
        subtitleOffsetMs = prefs.subtitleOffsetMs,
        dolbyVisionPolicy = prefs.dolbyVisionPolicy,
        colorToneMode = prefs.colorToneMode
    )

    private fun selectPlaybackKernel(fileName: String, title: String): PlayerKernel {
        if (!DolbyVisionCapability.looksLikeDolbyVision(fileName, title)) {
            return prefs.defaultPlayerKernel
        }
        val caps = DolbyVisionCapability.detect(this)
        return when (prefs.dolbyVisionPolicy) {
            DolbyVisionPolicy.COMPAT_MPV -> PlayerKernel.MPV
            DolbyVisionPolicy.NATIVE_EXO -> PlayerKernel.EXO
            DolbyVisionPolicy.AUTO ->
                if (caps.supportsTrueDolbyVision) PlayerKernel.EXO else PlayerKernel.MPV
        }
    }

    private fun initEngine(target: PlayerKernel) {
        if (BuildConfig.IS_TV) {
            if (engineSwitching) return
            persistPlayerPrefs()
            val pos = engine?.getCurrentPositionMs() ?: pendingSeekMs
            val looping = engine?.isLooping() ?: false
            val old = engine
            old?.listener = null
            engine = null
            engineSwitching = true
            val config = currentConfig(target)
            // TV 端 mpv 的 destroy/create 都会阻塞数秒，离开主线程避免遥控按键触发 ANR。
            Thread({
                runCatching { old?.release() }
                val created: PlayerEngine? = if (target == PlayerKernel.MPV) {
                    runCatching { MpvEngine(this, config) }.getOrNull()?.takeIf { it.isAvailable }
                } else {
                    null
                }
                runOnUiThread { finishTvEngineInit(target, config, created, pos, looping) }
            }, "engine-switch").start()
            return
        }

        persistPlayerPrefs()
        val pos = engine?.getCurrentPositionMs() ?: pendingSeekMs
        val looping = engine?.isLooping() ?: false
        // 切内核只重建引擎，HUD XML 只 inflate 一次；release HUD 会拆掉手势与电量广播。
        engine?.listener = null
        engine?.release()
        engine = null

        val config = currentConfig(target)
        val created: PlayerEngine = when (target) {
            PlayerKernel.MPV -> {
                val mpv = MpvEngine(this, config)
                if (mpv.isAvailable) {
                    mpv
                } else {
                    Toast.makeText(this, R.string.player_mpv_fallback, Toast.LENGTH_SHORT).show()
                    ExoEngine(this, config.copy(kernel = PlayerKernel.EXO))
                }
            }
            PlayerKernel.EXO -> ExoEngine(this, config)
        }
        bindCreatedEngine(created, pos, looping)
    }

    private fun finishTvEngineInit(
        target: PlayerKernel,
        config: PlayerConfig,
        prepared: PlayerEngine?,
        pos: Long,
        looping: Boolean
    ) {
        engineSwitching = false
        if (isFinishing || isDestroyed) {
            prepared?.release()
            return
        }
        val created: PlayerEngine = prepared ?: run {
            if (target == PlayerKernel.MPV) {
                Toast.makeText(this, R.string.player_mpv_fallback, Toast.LENGTH_SHORT).show()
            }
            ExoEngine(this, config.copy(kernel = PlayerKernel.EXO))
        }
        bindCreatedEngine(created, pos, looping)
    }

    private fun bindCreatedEngine(created: PlayerEngine, pos: Long, looping: Boolean) {
        created.onRequestMpvFallback = {
            if (!dvAutoSwitched && prefs.dolbyVisionPolicy == DolbyVisionPolicy.AUTO) {
                dvAutoSwitched = true
                Toast.makeText(
                    this,
                    "已自动切换至杜比视界色彩映射引擎",
                    Toast.LENGTH_SHORT
                ).show()
                initEngine(PlayerKernel.MPV)
            }
        }
        created.attachView(videoContainer)
        created.setSpeed(prefs.playbackSpeed)
        created.setAspect(prefs.aspectMode)
        created.setDecodeMode(prefs.decodeMode)
        created.setSubtitleOffsetMs(prefs.subtitleOffsetMs)
        created.setSubtitleTextSizeSp(prefs.subtitleTextSizeSp)
        created.setHdmiPassthrough(prefs.hdmiPassthrough)
        created.setLooping(looping)
        engine = created
        applyWindowColorMode(created.kernel)
        hud?.bind(created, this)
        wrapEngineListener(created)
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
        if (currentStreamUrl.isNotEmpty()) {
            loadCurrentStream(pos)
        }
    }

    /**
     * HUD bind 会占用 [PlayerEngine.listener]，这里再包一层，业务事件才不会丢。
     */
    private fun wrapEngineListener(created: PlayerEngine) {
        val hudListener = created.listener
        created.listener = object : PlayerEngineListener {
            override fun onPlaybackStateChanged(isPlaying: Boolean, isBuffering: Boolean) {
                hudListener?.onPlaybackStateChanged(isPlaying, isBuffering)
                roomBuffering = isBuffering
                if (!isBuffering && launchArgs.mode == "room") {
                    if (roomLastPlaying != isPlaying) {
                        roomLastPlaying = isPlaying
                        val rs = roomSync
                        if (rs != null && !rs.isApplyingRemote() && rs.canControl()) {
                            val epId = currentRoomEpisodeId()
                            val posSec = (created.getCurrentPositionMs().coerceAtLeast(0L)) / 1000.0
                            rs.publishLocalState(
                                playing = isPlaying,
                                positionSec = posSec,
                                playbackRate = prefs.playbackSpeed.toDouble(),
                                episodeId = epId,
                                action = if (isPlaying) "play" else "pause"
                            )
                        }
                    }
                }
            }

            override fun onTracksChanged(tracks: List<TrackItem>) {
                hudListener?.onTracksChanged(tracks)
                currentTracks = tracks
                maybeApplyAudioPreference(tracks)
                pendingSelectTrack?.let { pending ->
                    val match = tracks.firstOrNull {
                        it.kind == pending.kind &&
                            (it.id == pending.id || it.displayName == pending.displayName)
                    }
                    if (match != null) {
                        created.selectTrack(match)
                        pendingSelectTrack = null
                    }
                }
            }

            override fun onPlayerError(message: String) {
                hudListener?.onPlayerError(message)
                DiagnosticLog.e("play", "player error q=$currentQualityKey ${DiagnosticLog.redact(currentStreamUrl)} $message")
                val decoderFailure = isDecoderFailure(message)
                if (decoderFailure) {
                    val kernel = engine?.kernel
                    if (kernel == PlayerKernel.EXO && !decoderFallbackToMpvTried) {
                        decoderFallbackToMpvTried = true
                        DiagnosticLog.w("play", "EXO decoder failed, auto switching to MPV: $message")
                        Toast.makeText(
                            this@MoonCastPlayerActivity,
                            "硬解不兼容，已自动切换 MPV 播放",
                            Toast.LENGTH_SHORT
                        ).show()
                        initEngine(PlayerKernel.MPV)
                        return
                    }
                    if (kernel == PlayerKernel.MPV &&
                        engine?.getDecodeMode() == DecodeMode.HARDWARE &&
                        !decoderFallbackToSoftTried
                    ) {
                        decoderFallbackToSoftTried = true
                        DiagnosticLog.w("play", "MPV hwdec failed, auto switching to software decode: $message")
                        Toast.makeText(
                            this@MoonCastPlayerActivity,
                            "硬解异常，已自动切换软解播放",
                            Toast.LENGTH_SHORT
                        ).show()
                        // 仅对当前播放会话临时降级软解，严禁覆写全局 prefs.decodeMode 污染后续影片
                        engine?.setDecodeMode(DecodeMode.SOFTWARE)
                        return
                    }
                }
                val file = playInfo?.fileName.orEmpty()
                if (!dvAutoSwitched &&
                    engine?.kernel == PlayerKernel.EXO &&
                    prefs.dolbyVisionPolicy == DolbyVisionPolicy.AUTO &&
                    DolbyVisionCapability.looksLikeDolbyVision(file, launchArgs.title)
                ) {
                    dvAutoSwitched = true
                    Toast.makeText(
                        this@MoonCastPlayerActivity,
                        "已自动切换至杜比视界色彩映射引擎",
                        Toast.LENGTH_SHORT
                    ).show()
                    initEngine(PlayerKernel.MPV)
                    return
                }
                if (!decoderFailure && !retriedCurrentStream && currentStreamUrl.isNotBlank()) {
                    retriedCurrentStream = true
                    DiagnosticLog.i("play", "retry resolve+reload after source error")
                    loadCurrentStream(engine?.getCurrentPositionMs() ?: pendingSeekMs)
                    return
                }
                Toast.makeText(this@MoonCastPlayerActivity, message, Toast.LENGTH_LONG).show()
            }

            override fun onPlaybackEnded() {
                hudListener?.onPlaybackEnded()
                playNextOrStay()
            }

            override fun onVideoSizeChanged(size: VideoSizeInfo) {
                hudListener?.onVideoSizeChanged(size)
            }

            override fun onMediaInfo(info: MediaInfoSnapshot) {
                hudListener?.onMediaInfo(info)
            }

            override fun onNetworkSpeed(bytesPerSec: Long) {
                hudListener?.onNetworkSpeed(bytesPerSec)
            }
        }
    }

    private fun backfillShareEpisodesIfNeeded() {
        if (launchArgs.mode != "preview" || episodeList.size > 1 || launchArgs.shareUrl.isBlank()) return
        lifecycleScope.launch {
            val allFiles = runCatching { api.inspectShare(launchArgs.shareUrl, launchArgs.sharePwd) }
                .getOrNull().orEmpty()
            val videos = allFiles.filter { it.isVideo }
            if (videos.size <= 1) return@launch
            val curName = episodeList.getOrNull(currentIndex)?.fileName
                ?.ifBlank { currentEpisodeName }
                ?.ifBlank { playInfo?.fileName.orEmpty() }
                ?: playInfo?.fileName.orEmpty()
            val normCurName = normalizeEpisodeName(curName)
            val matchedDir = videos.firstOrNull {
                curName.isNotBlank() &&
                    (it.fileName.equals(curName, ignoreCase = true) ||
                        (normCurName.isNotBlank() && normalizeEpisodeName(it.fileName) == normCurName))
            }?.relPath?.substringBeforeLast('/', "")
                ?: videos.first().relPath.substringBeforeLast('/', "")
            val sameDir = videos.filter { it.relPath.substringBeforeLast('/', "") == matchedDir }
            val chosen = if (sameDir.isNotEmpty()) sameDir else videos
            if (chosen.size <= 1) return@launch

            if (episodeList.size > 1) return@launch
            val activeFid = currentFid.ifBlank { launchArgs.fid }
            val rebuilt = chosen.map { sf ->
                val isCurrent = curName.isNotBlank() &&
                    (sf.fileName.equals(curName, ignoreCase = true) ||
                        (normCurName.isNotBlank() && normalizeEpisodeName(sf.fileName) == normCurName))
                PlayerEpisodeArg(
                    fid = if (isCurrent) activeFid else "",
                    title = sf.fileName,
                    fileName = sf.fileName,
                    episodeName = sf.fileName,
                    shareFid = sf.fid
                )
            }
            episodeList.clear()
            episodeList.addAll(rebuilt)
            calibrateEpisodeSelection(playInfo, currentIndex, isExplicitSwitch = false)
        }
    }

    private fun stripEpisodeDecoration(raw: String): String {
        var s = raw.trim().replace(Regex("""^P\d+\s*·\s*""", RegexOption.IGNORE_CASE), "")
        val dotIdx = s.lastIndexOf('.')
        if (dotIdx > 0 && s.length - dotIdx <= 6) {
            val ext = s.substring(dotIdx + 1).lowercase()
            if (ext in VIDEO_EXTENSIONS) {
                s = s.substring(0, dotIdx)
            }
        }
        return s.trim()
    }

    private fun normalizeEpisodeName(raw: String): String =
        stripEpisodeDecoration(raw).replace(Regex("""[\s._-]+"""), "").lowercase()

    private fun episodeMatchesName(ep: PlayerEpisodeArg, targetRaw: String, level: Int): Boolean {
        val candidates = listOf(ep.fileName, ep.episodeName, ep.title).filter { it.isNotBlank() }
        if (candidates.isEmpty() || targetRaw.isBlank()) return false
        return when (level) {
            0 -> candidates.any { it.trim().equals(targetRaw.trim(), ignoreCase = true) }
            1 -> {
                val targetStripped = stripEpisodeDecoration(targetRaw)
                targetStripped.isNotBlank() && candidates.any {
                    stripEpisodeDecoration(it).equals(targetStripped, ignoreCase = true)
                }
            }
            else -> {
                val targetNorm = normalizeEpisodeName(targetRaw)
                targetNorm.isNotBlank() && candidates.any { normalizeEpisodeName(it) == targetNorm }
            }
        }
    }

    private fun calibrateEpisodeSelection(
        info: PlayInfo?,
        targetIndex: Int = currentIndex,
        isExplicitSwitch: Boolean = false
    ) {
        val resolvedFid = info?.fileId?.takeIf { it.isNotBlank() }
        if (resolvedFid != null) {
            currentFid = resolvedFid
        }
        val playFileName = info?.fileName?.trim().orEmpty()
        if (episodeList.isEmpty()) {
            if (currentEpisodeName.isBlank() && playFileName.isNotBlank()) {
                currentEpisodeName = playFileName
                hud?.setTitle(displayTitle())
            }
            return
        }

        val activeFid = currentFid.ifBlank { launchArgs.fid }
        if (isExplicitSwitch && targetIndex in episodeList.indices) {
            currentIndex = targetIndex
            if (info != null && activeFid.isNotBlank() && episodeList[targetIndex].fid != activeFid) {
                episodeList[targetIndex] = episodeList[targetIndex].copy(fid = activeFid)
            }
            val targetEp = episodeList[targetIndex]
            currentEpisodeName = targetEp.episodeName
                .ifBlank { targetEp.title }
                .ifBlank { playFileName }
            hud?.setTitle(displayTitle())
            hud?.setHasPrevNext(hasPrev(), hasNext())
            return
        }

        var matchedIdx = -1

        if (activeFid.isNotBlank()) {
            if (targetIndex in episodeList.indices && episodeList[targetIndex].fid == activeFid) {
                matchedIdx = targetIndex
            } else {
                matchedIdx = episodeList.indexOfFirst { it.fid.isNotBlank() && it.fid == activeFid }
            }
        }

        val matchTargetName = playFileName.ifBlank { currentEpisodeName }
        if (matchedIdx < 0 && matchTargetName.isNotBlank()) {
            for (level in 0..2) {
                if (targetIndex in episodeList.indices && episodeMatchesName(episodeList[targetIndex], matchTargetName, level)) {
                    matchedIdx = targetIndex
                    break
                }
                val found = episodeList.indexOfFirst { episodeMatchesName(it, matchTargetName, level) }
                if (found >= 0) {
                    matchedIdx = found
                    break
                }
            }
        }

        if (matchedIdx >= 0) {
            currentIndex = matchedIdx
            if (info != null && activeFid.isNotBlank() && episodeList[matchedIdx].fid != activeFid) {
                episodeList[matchedIdx] = episodeList[matchedIdx].copy(fid = activeFid)
            }
            val matchedEp = episodeList[matchedIdx]
            currentEpisodeName = matchedEp.episodeName
                .ifBlank { matchedEp.title }
                .ifBlank { playFileName }
        } else if (playFileName.isNotBlank() && currentEpisodeName.isBlank()) {
            currentEpisodeName = playFileName
        }

        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
    }

    private fun loadEpisodeAt(
        index: Int,
        startPositionMs: Long,
        isExplicitSwitch: Boolean = false
    ) {
        val previousIndex = currentIndex
        val previousFid = currentFid
        val ep = episodeList.getOrNull(index)
        if (isExplicitSwitch && ep == null) {
            Toast.makeText(this, R.string.player_missing_fid, Toast.LENGTH_LONG).show()
            return
        }

        val plan = buildEpisodeSwitchPlan(
            mode = launchArgs.mode,
            ep = ep,
            index = index,
            previousIndex = previousIndex,
            previousFid = previousFid,
            launchFid = launchArgs.fid,
            isExplicitSwitch = isExplicitSwitch
        )
        if (plan.rawFid.isBlank() && plan.effectiveShareFid.isBlank()) {
            Toast.makeText(this, R.string.player_missing_fid, Toast.LENGTH_LONG).show()
            return
        }

        episodeLoadJob?.cancel()
        streamLoadJob?.cancel()
        val gen = ++episodeLoadGen
        ++streamLoadGen

        val targetEpName = ep?.episodeName
            ?.ifBlank { ep.title }
            ?.ifBlank { ep.fileName }
            .orEmpty()
        val epFileName = ep?.fileName
            ?.ifBlank { ep.episodeName.ifBlank { ep.title } }
            ?: targetEpName.ifBlank { currentEpisodeName }

        if (index in episodeList.indices) {
            currentIndex = index
        }
        if (targetEpName.isNotBlank()) {
            currentEpisodeName = targetEpName
        }
        currentFid = plan.initialCurrentFid
        skipIntroSkippedKey = ""
        skipOutroSkippedKey = ""
        appliedAutoAudioPref = false
        retriedCurrentStream = false
        decoderFallbackToMpvTried = false
        decoderFallbackToSoftTried = false
        pendingSeekMs = startPositionMs
        hud?.setTitle(displayTitle())
        hud?.setHasPrevNext(hasPrev(), hasNext())
        if (isExplicitSwitch && targetEpName.isNotBlank()) {
            switchToast?.cancel()
            switchToast = Toast.makeText(this, "正在切换至 $targetEpName", Toast.LENGTH_SHORT).also {
                it.show()
            }
        }

        DiagnosticLog.i(
            "play",
            "loadEpisodeAt gen=$gen mode=${launchArgs.mode} explicit=$isExplicitSwitch " +
                "prevIdx=$previousIndex targetIdx=$index title=$targetEpName file=$epFileName " +
                "rawFid=${plan.rawFid} prevFid=$previousFid shareFid=${plan.shareFid} " +
                "forceShareSwitch=${plan.forceShareSwitch}"
        )

        episodeLoadJob = lifecycleScope.launch {
            val result = runCatching {
                var info: PlayInfo? = null
                if (launchArgs.mode == "room" && launchArgs.roomId.isNotBlank()) {
                    val epId = ep?.episodeId ?: 0L
                    info = api.resolveRoomPlay(launchArgs.roomId, epId)
                } else if (!plan.forceShareSwitch && plan.rawFid.isNotBlank()) {
                    info = runCatching { api.resolvePlay(plan.rawFid) }
                        .onFailure { if (it is CancellationException) throw it }
                        .getOrNull()
                }
                if (gen != episodeLoadGen) return@runCatching null

                if (info == null && plan.effectiveShareFid.isNotBlank()) {
                    val rebuildPreview: suspend () -> com.mooncast.app.api.PreparePreviewResult = {
                        api.preparePreview(
                            shareUrl = launchArgs.shareUrl,
                            sharePwd = launchArgs.sharePwd,
                            titleHint = launchArgs.title,
                            mediaType = if (episodeList.size > 1) "tv" else "movie",
                            fileIds = listOf(plan.effectiveShareFid),
                            timeoutSeconds = 90L
                        )
                    }
                    val prep = if (activeSessionId.isNotBlank()) {
                        runCatching {
                            api.switchShareFile(
                                activeSessionId,
                                plan.effectiveShareFid,
                                epFileName,
                                timeoutSeconds = 60L
                            )
                        }.getOrElse { switchErr ->
                            if (switchErr is CancellationException) throw switchErr
                            if (launchArgs.shareUrl.isNotBlank()) {
                                DiagnosticLog.w(
                                    "play",
                                    "switchShareFile failed, rebuilding preview session: ${switchErr.message}"
                                )
                                rebuildPreview()
                            } else {
                                throw switchErr
                            }
                        }
                    } else if (launchArgs.shareUrl.isNotBlank()) {
                        rebuildPreview()
                    } else {
                        throw IllegalStateException("预览会话已过期，请从列表重新打开")
                    }
                    if (gen != episodeLoadGen) return@runCatching null

                    if (prep.sessionId.isNotBlank()) {
                        activeSessionId = prep.sessionId
                    }
                    val realFid = prep.play.fileId.ifBlank { prep.primaryFid }
                    if (realFid.isNotBlank()) {
                        currentFid = realFid
                        if (index in episodeList.indices) {
                            episodeList[index] = episodeList[index].copy(
                                fid = realFid,
                                shareFid = episodeList[index].shareFid.ifBlank { plan.effectiveShareFid }
                            )
                        }
                    }
                    prep.subtitles.forEach { sub ->
                        val extSub = subToExternal(sub)
                        if (externalSubs.none { it.url == extSub.url }) {
                            externalSubs += extSub
                        }
                    }
                    info = prep.play
                    val prepHasStream = !info.original?.url.isNullOrBlank() ||
                        !info.original?.stream302Url.isNullOrBlank() ||
                        !info.original?.directUrl.isNullOrBlank() || info.transcodes.isNotEmpty()
                    if (!prepHasStream && realFid.isNotBlank()) {
                        info = api.resolvePlay(realFid)
                    }
                }
                if (gen != episodeLoadGen) return@runCatching null

                val resolvedInfo = info ?: if (!plan.forceShareSwitch && plan.rawFid.isNotBlank()) {
                    api.resolvePlay(plan.rawFid)
                } else {
                    throw IllegalStateException("未找到可用剧集播放流")
                }
                if (launchArgs.mediaItemId > 0L &&
                    externalSubs.none { it.url.contains("/stream/subtitle/") }
                ) {
                    runCatching { api.getLibrarySubtitles(launchArgs.mediaItemId) }
                        .onFailure { if (it is CancellationException) throw it }
                        .getOrNull()
                        ?.forEach { externalSubs += subToExternal(it) }
                }
                resolvedInfo
            }

            if (gen != episodeLoadGen) return@launch
            result.onSuccess { info ->
                if (info == null || gen != episodeLoadGen) return@onSuccess
                playInfo = info
                calibrateEpisodeSelection(info, index, isExplicitSwitch)
                DiagnosticLog.i(
                    "play",
                    "resolvePlay gen=$gen targetIdx=$index currentIdx=$currentIndex fid=$currentFid " +
                        "targetTitle=$targetEpName targetShareFid=${plan.effectiveShareFid} " +
                        "resolvedFile=${info.fileName} size=${info.fileSize} " +
                        "orig=${info.original?.stream302Url?.isNotBlank()} tc=${info.transcodes.size} " +
                        "rec=${info.recommendedMode}/${info.recommendedResolution}"
                )
                val origDirect = info.original?.directUrl?.takeIf { it.startsWith("http") }.orEmpty()
                val origUrl = origDirect.ifBlank {
                    info.original?.stream302Url?.takeIf { it.isNotBlank() }
                        ?: info.original?.url.orEmpty()
                }
                val fallbackTc = info.transcodes.firstOrNull()?.let { pickTranscodeUrl(it) }.orEmpty()
                val prefQuality = if (!BuildConfig.IS_TV) prefs.defaultQuality else "original"
                val preferredTc = if (prefQuality == "4k" || prefQuality == "1080p") {
                    val needle = if (prefQuality == "4k") "4k" else "1080"
                    info.transcodes.firstOrNull { tc ->
                        pickTranscodeUrl(tc).isNotBlank() &&
                            (tc.resolution.contains(needle, ignoreCase = true) ||
                                tc.label.contains(needle, ignoreCase = true))
                    }
                } else {
                    null
                }
                val (chosenUrl, chosenQualityKey) = if (preferredTc != null) {
                    pickTranscodeUrl(preferredTc) to preferredTc.resolution
                } else if (origUrl.isNotBlank()) {
                    origUrl to "original"
                } else {
                    fallbackTc to (info.transcodes.firstOrNull()?.resolution ?: "transcode")
                }
                if (chosenUrl.isBlank()) {
                    DiagnosticLog.e("play", "no playable url in PlayInfo")
                    Toast.makeText(this@MoonCastPlayerActivity, "未找到可用播放流", Toast.LENGTH_LONG).show()
                    return@onSuccess
                }
                currentQualityKey = chosenQualityKey
                applyStreamSource(chosenUrl, currentQualityKey, info)
                loadCurrentStream(startPositionMs)
            }.onFailure { err ->
                if (err is CancellationException || gen != episodeLoadGen) return@onFailure
                DiagnosticLog.e("play", "loadEpisodeAt failed gen=$gen targetIdx=$index", err)
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    err.message ?: "解析播放流失败",
                    Toast.LENGTH_LONG
                ).show()
            }
        }
    }

    private fun applyStreamSource(url: String, qualityKey: String, info: PlayInfo? = playInfo) {
        currentStreamUrl = url
        currentQualityKey = qualityKey
        if (qualityKey == "original") {
            currentDirectHeaders = info?.original?.directHeaders ?: emptyMap()
            playViaLocalProxy = true
        } else {
            currentDirectHeaders = emptyMap()
            playViaLocalProxy = !StreamRedirectResolver.looksLikeHls(url)
        }
    }

    private fun loadCurrentStream(startPositionMs: Long) {
        val url = currentStreamUrl
        if (url.isBlank()) return
        streamLoadJob?.cancel()
        val gen = ++streamLoadGen
        streamLoadJob = lifecycleScope.launch {
            if (url.contains("/api/v1/stream/original/")) {
                DiagnosticLog.e("play", "blocked NAS original proxy ${DiagnosticLog.redact(url)}")
                Toast.makeText(this@MoonCastPlayerActivity, "原画禁止走 NAS 代理", Toast.LENGTH_LONG).show()
                return@launch
            }
            val sniffHeaders = streamHeadersFor(url)
            val resolved = withContext(Dispatchers.IO) {
                if (!isMoonCastUrl(url) || StreamRedirectResolver.looksLikeHls(url)) {
                    ResolvedStream(url, url, StreamRedirectResolver.guessMime(url, ""), emptyList(), 0)
                } else {
                    runCatching { StreamRedirectResolver.resolve(url, sniffHeaders) }
                        .onFailure { DiagnosticLog.e("play", "sniff 302 failed", it) }
                        .getOrElse {
                            ResolvedStream(url, url, StreamRedirectResolver.guessMime(url, ""), emptyList(), 0)
                        }
                }
            }
            if (gen != streamLoadGen) return@launch
            DiagnosticLog.i(
                "play",
                "q=$currentQualityKey proxy=$playViaLocalProxy directHdr=${currentDirectHeaders.keys.joinToString()} ${resolved.summary()}"
            )
            var playUrl = resolved.playUrl.ifBlank { url }
            var playHeaders = playbackHeadersFor(playUrl)
            if (currentQualityKey == "original" && isMoonCastUrl(playUrl)) {
                DiagnosticLog.e("play", "original still on NAS host, refuse")
                Toast.makeText(this@MoonCastPlayerActivity, "无法直连 CDN，原画未签发", Toast.LENGTH_LONG).show()
                return@launch
            }
            if (playViaLocalProxy && !StreamRedirectResolver.looksLikeHls(playUrl) && !isMoonCastUrl(playUrl)) {
                val proxyThreads = prefs.effectiveProxyThreads(this@MoonCastPlayerActivity)
                playUrl = withContext(Dispatchers.IO) {
                    LocalMultiThreadProxy.register(
                        playUrl,
                        playHeaders,
                        playInfo?.fileSize ?: 0L,
                        proxyThreads
                    )
                }
                if (gen != streamLoadGen) return@launch
                playHeaders = emptyMap()
                DiagnosticLog.i("play", "local proxy $playUrl threads=$proxyThreads")
            }
            engine?.load(
                url = playUrl,
                headers = playHeaders,
                resumePositionMs = startPositionMs.coerceAtLeast(0L),
                title = displayTitle(),
                fileName = playInfo?.fileName?.ifBlank {
                    episodeList.getOrNull(currentIndex)?.fileName.orEmpty()
                }.orEmpty(),
                externalSubtitles = externalSubs.toList(),
                containerHint = playInfo?.container.orEmpty(),
                streamMode = qualityDisplayLabel(),
                fileSize = playInfo?.fileSize ?: 0L
            )
        }
    }

    /**
     * 嗅探 302 时：月映入口可以带 token（在 URL 里），不要带 Cookie/Authorization 以免跟到 CDN。
     * Range 代理 / 字幕代理没有 token 时才带鉴权头。
     */
    private fun streamHeadersFor(url: String): Map<String, String> = playbackHeadersFor(url)

    private fun playbackHeadersFor(url: String): Map<String, String> {
        if (currentDirectHeaders.isNotEmpty() && !isMoonCastUrl(url)) {
            return currentDirectHeaders
        }
        val headers = linkedMapOf(
            "User-Agent" to PlayerHttp.BROWSER_UA,
            "Accept" to "*/*"
        )
        if (needsMoonCastAuth(url)) {
            headers.putAll(api.authHeadersMap())
        }
        // TV 免 Cookie 通道禁止加 Referer: pan.quark.cn，实测会限速到码率以下。
        return headers
    }

    private fun isMoonCastUrl(url: String): Boolean {
        val u = url.lowercase()
        if (u.contains("/api/v1/")) return true
        val playHost = ResolvedStream.hostOf(url)
        val apiHost = ResolvedStream.hostOf(api.baseUrl())
        return playHost.isNotBlank() && apiHost.isNotBlank() && playHost.equals(apiHost, true)
    }

    private fun needsMoonCastAuth(url: String): Boolean {
        if (url.contains("token=", ignoreCase = true)) return false
        return isMoonCastUrl(url)
    }

    private fun pickTranscodeUrl(tc: TranscodeStream): String {
        // TVBox 同类：转码也优先 302 直连 CDN，NAS 上的 m3u8 代理只作兜底。
        return tc.stream302Url.ifBlank { tc.m3u8Url.ifBlank { tc.url } }
    }

    private fun qualityDisplayLabel(): String {
        if (currentQualityKey == "original") return "原画 302 直连"
        return playInfo?.transcodes?.firstOrNull { it.resolution == currentQualityKey }?.label
            ?: "云端转码 $currentQualityKey"
    }

    private fun subToExternal(sub: CloudSubtitle): ExternalSubSource {
        val url = api.resolveAbsoluteUrl(sub.url.ifBlank { "/api/v1/stream/subtitle/${sub.fid}" })
        return ExternalSubSource(url = url, title = sub.fileName.ifBlank { "外挂字幕" })
    }

    private fun maybeApplyAudioPreference(tracks: List<TrackItem>) {
        if (appliedAutoAudioPref) return
        val audio = tracks.filter { it.kind == TrackKind.AUDIO }
        if (audio.isEmpty()) return
        appliedAutoAudioPref = true
        val prefKw = prefs.getMediaAudioPreference(launchArgs.mediaKey)
        val idx = TrackFormatter.findPreferred(audio, prefKw)
        if (idx >= 0 && !audio[idx].selected) {
            val target = audio[idx]
            if (!target.supported && engine?.kernel != PlayerKernel.MPV) {
                pendingSelectTrack = target
                initEngine(PlayerKernel.MPV)
            } else {
                engine?.selectTrack(target)
            }
        }
    }

    private fun persistPlayerPrefs() {
        val e = engine ?: return
        // 倍速与画面比例允许记忆；内核与硬软解切换仅对当前视频生效，默认保持智能硬解优先（仅在客户端设置页修改才持久化）
        prefs.playbackSpeed = e.getSpeed()
        prefs.aspectMode = e.getAspect()
    }

    private fun playNextOrStay() {
        val nextIdx = currentIndex + 1
        if (nextIdx in episodeList.indices) {
            switchToEpisode(nextIdx)
        } else {
            hud?.setHudVisible(true)
        }
    }

    private fun switchToEpisode(index: Int) {
        if (index !in episodeList.indices) return
        snapshotHistoryIndependent()
        if (launchArgs.mode == "room" && !roomRemoteSwitching) {
            val targetEpId = episodeList[index].episodeId.takeIf { it > 0L } ?: 0L
            if (targetEpId > 0L) {
                roomSync?.publishLocalState(
                    playing = true,
                    positionSec = 0.0,
                    playbackRate = prefs.playbackSpeed.toDouble(),
                    episodeId = targetEpId,
                    action = "episode"
                )
            }
        }
        loadEpisodeAt(index, 0L, isExplicitSwitch = true)
    }

    private fun switchQuality(url: String, qualityKey: String) {
        if (url.isBlank()) return
        val pos = engine?.getCurrentPositionMs() ?: 0L
        applyStreamSource(url, qualityKey)
        retriedCurrentStream = false
        DiagnosticLog.i("play", "switch quality $qualityKey")
        loadCurrentStream(pos)
    }

    private fun startBackgroundJobs() {
        historyJob = lifecycleScope.launch {
            while (isActive) {
                delay(10_000)
                pushWatchHistory()
            }
        }
        if (launchArgs.mode == "preview") {
            heartbeatJob = lifecycleScope.launch {
                while (isActive) {
                    delay(60_000)
                    if (activeSessionId.isNotBlank()) {
                        api.heartbeatPreview(activeSessionId)
                    }
                }
            }
        }
    }

    private fun currentShareFid(): String =
        episodeList.getOrNull(currentIndex)?.shareFid.orEmpty()

    private fun destroyPreviewOnExit() {
        if (previewDestroyedSent) return
        if (launchArgs.mode != "preview") return
        if (launchArgs.mediaItemId > 0L) return
        val sid = activeSessionId.ifBlank { launchArgs.sessionId }.trim()
        if (sid.isBlank()) return
        previewDestroyedSent = true
        CoroutineScope(SupervisorJob() + Dispatchers.IO).launch {
            runCatching { api.destroyPreview(sid) }
        }
    }

    private suspend fun pushWatchHistory() {
        val key = launchArgs.mediaKey
        if (key.isBlank()) return
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        if (posSec <= 0.0) return
        api.upsertHistory(
            mediaKey = key,
            title = launchArgs.title,
            quarkFid = currentFid,
            episodeName = currentEpisodeName,
            positionSec = posSec,
            durationSec = durSec,
            posterPath = launchArgs.posterPath,
            shareUrl = launchArgs.shareUrl,
            sharePwd = launchArgs.sharePwd,
            shareFid = currentShareFid()
        )
    }

    /**
     * finish / onDestroy 时必须用独立 IO 作用域上报末次进度，
     * 不能用 lifecycleScope（会被 finish 立刻取消）。
     */
    private fun snapshotHistoryIndependent() {
        val key = launchArgs.mediaKey
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        if (key.isBlank() || posSec <= 0.0) return
        val title = launchArgs.title
        val fid = currentFid
        val epName = currentEpisodeName
        val poster = launchArgs.posterPath
        val shareUrl = launchArgs.shareUrl
        val sharePwd = launchArgs.sharePwd
        val shareFid = currentShareFid()
        CoroutineScope(SupervisorJob() + Dispatchers.IO).launch {
            runCatching {
                api.upsertHistory(
                    mediaKey = key,
                    title = title,
                    quarkFid = fid,
                    episodeName = epName,
                    positionSec = posSec,
                    durationSec = durSec,
                    posterPath = poster,
                    shareUrl = shareUrl,
                    sharePwd = sharePwd,
                    shareFid = shareFid
                )
            }
        }
    }

    // ---- HUD Callbacks（硬解/倍速/比例/选轨由控制器自己处理） ----

    override fun onBack() = finishWithResult()

    override fun onCast() {
        caster.startSystemCast(currentStreamUrl, displayTitle())
    }

    override fun onStar() {
        Toast.makeText(this, "收藏请到详情页操作", Toast.LENGTH_SHORT).show()
    }

    override fun onKernelToggle(current: PlayerKernel) {
        dvAutoSwitched = false
        initEngine(current.toggle())
    }

    override fun onQuality() = showQualityPicker()

    override fun onEpisode() = showEpisodePicker()

    override fun onRefresh() {
        decoderFallbackToMpvTried = false
        decoderFallbackToSoftTried = false
        retriedCurrentStream = false
        loadCurrentStream(engine?.getCurrentPositionMs() ?: 0L)
    }

    override fun onRotate() {
        requestedOrientation =
            if (requestedOrientation == ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT) {
                ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            } else {
                ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
            }
    }

    override fun onNeedMpv(track: TrackItem) {
        pendingSelectTrack = track
        if (engine?.kernel != PlayerKernel.MPV) {
            initEngine(PlayerKernel.MPV)
        }
    }

    override fun onSubtitleSearch() {
        OnlineSubtitleSearchDialog.show(
            activity = this,
            scope = lifecycleScope,
            api = api,
            title = launchArgs.title.ifBlank { currentTitle },
            fileName = playInfo?.fileName.orEmpty(),
            onAdopt = { adoptAndLoadSubtitle(it) }
        )
    }

    override fun onPrev() {
        if (hasPrev()) switchToEpisode(currentIndex - 1)
    }

    override fun onNext() {
        if (hasNext()) switchToEpisode(currentIndex + 1)
    }

    // ---- 片头 / 片尾自动跳过（TV 端 HUD 可设置，登录后与服务端同步） ----

    private fun skipMarkMediaKey(): String {
        val raw = launchArgs.mediaKey.trim()
        if (raw.startsWith("preview:") && launchArgs.shareUrl.isNotBlank()) {
            return "share:${launchArgs.shareUrl.trim()}"
        }
        return raw
    }

    private fun currentSkipEpisodeKey(): String =
        "$currentIndex:$currentFid:$currentEpisodeName"

    private fun loadSkipMarks() {
        if (!BuildConfig.IS_TV) return
        val key = skipMarkMediaKey()
        if (key.isBlank()) return
        val (localIntro, localOutro) = prefs.getLocalSkipMarks(key)
        applySkipMarks(localIntro, localOutro)
        if (prefs.authToken.isBlank()) return
        val rev = skipMarksRevision
        skipMarksJob?.cancel()
        skipMarksJob = lifecycleScope.launch {
            val remote = runCatching { api.getSkipMarks(key) }.getOrNull() ?: return@launch
            if (rev != skipMarksRevision) return@launch
            applySkipMarks(remote.introSec, remote.outroSec)
            prefs.setLocalSkipMarks(key, remote.introSec, remote.outroSec)
        }
    }

    private fun applySkipMarks(introSec: Double, outroSec: Double) {
        skipIntroSec = introSec.takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        skipOutroSec = outroSec.takeIf { it.isFinite() && it >= 0.0 } ?: 0.0
        hud?.setSkipMarks(skipIntroSec, skipOutroSec)
    }

    private fun saveSkipMarks(introSec: Double, outroSec: Double, hint: String) {
        skipMarksRevision++
        applySkipMarks(introSec, outroSec)
        val key = skipMarkMediaKey()
        if (key.isNotBlank()) {
            prefs.setLocalSkipMarks(key, skipIntroSec, skipOutroSec)
            if (prefs.authToken.isNotBlank()) {
                val i = skipIntroSec
                val o = skipOutroSec
                CoroutineScope(SupervisorJob() + Dispatchers.IO).launch {
                    runCatching { api.upsertSkipMarks(key, i, o) }
                        .onFailure { err ->
                            DiagnosticLog.w("skip", "upsertSkipMarks failed: ${err.message}")
                        }
                }
            }
        }
        showPlayerHint(hint)
    }

    private fun showPlayerHint(text: String) {
        if (BuildConfig.IS_TV) {
            hud?.showHint(text)
        } else {
            Toast.makeText(this, text, Toast.LENGTH_SHORT).show()
        }
    }

    private fun formatSkipClock(sec: Double): String {
        val total = kotlin.math.round(sec).toLong().coerceAtLeast(0L)
        val h = total / 3600
        val m = (total % 3600) / 60
        val s = total % 60
        return if (h > 0) {
            String.format(java.util.Locale.US, "%d:%02d:%02d", h, m, s)
        } else {
            String.format(java.util.Locale.US, "%d:%02d", m, s)
        }
    }

    override fun onSkipIntro() {
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val intro = kotlin.math.round(posSec).toDouble().coerceAtLeast(0.0)
        val msg = getString(com.mooncast.player.R.string.player_skip_intro_set_toast, formatSkipClock(intro))
        saveSkipMarks(intro, skipOutroSec, msg)
    }

    override fun onSkipOutro() {
        val durationMs = engine?.getDurationMs() ?: 0L
        if (durationMs <= 0L) {
            showPlayerHint(getString(com.mooncast.player.R.string.player_skip_no_duration))
            return
        }
        val posMs = (engine?.getCurrentPositionMs() ?: 0L).coerceIn(0L, durationMs)
        val tail = kotlin.math.round((durationMs - posMs) / 1000.0).toDouble().coerceAtLeast(0.0)
        // 当前这一集正在设置位置，不立刻切走；从下一集开始自动跳过片尾
        skipOutroSkippedKey = currentSkipEpisodeKey()
        val msg = getString(com.mooncast.player.R.string.player_skip_outro_set_toast, formatSkipClock(tail))
        saveSkipMarks(skipIntroSec, tail, msg)
    }

    override fun onClearSkipMarks() {
        skipIntroSkippedKey = ""
        skipOutroSkippedKey = ""
        saveSkipMarks(0.0, 0.0, getString(com.mooncast.player.R.string.player_skip_cleared_toast))
    }

    override fun onPlaybackProgress(positionMs: Long, durationMs: Long) {
        if (!BuildConfig.IS_TV) return
        if (exitInProgress || episodeLoadJob?.isActive == true) return
        if (durationMs <= 0L) return
        val player = engine ?: return
        val epKey = currentSkipEpisodeKey()

        if (skipIntroSec > 5.0) {
            val introMs = (skipIntroSec * 1000.0).toLong()
            if (positionMs <= 5_000L &&
                positionMs < introMs - 1_500L &&
                skipIntroSkippedKey != epKey
            ) {
                skipIntroSkippedKey = epKey
                player.seekTo(introMs)
                showPlayerHint(getString(com.mooncast.player.R.string.player_skip_intro_done_hint))
                return
            }
        }

        if (hasNext() && skipOutroSec > 5.0 && durationMs > 60_000L) {
            val outroMs = (skipOutroSec * 1000.0).toLong()
            val remaining = durationMs - positionMs
            if (remaining <= outroMs &&
                remaining > 1_500L &&
                skipOutroSkippedKey != epKey
            ) {
                skipOutroSkippedKey = epKey
                showPlayerHint(getString(com.mooncast.player.R.string.player_skip_outro_done_hint))
                switchToEpisode(currentIndex + 1)
            }
        }
    }

    private fun showQualityPicker() {
        val info = playInfo
        val labels = mutableListOf<String>()
        val urls = mutableListOf<String>()
        val keys = mutableListOf<String>()
        val origDirect = info?.original?.directUrl?.takeIf { it.startsWith("http") }.orEmpty()
        val origUrl = origDirect.ifBlank {
            info?.original?.stream302Url?.ifBlank { info.original.url }.orEmpty()
        }
        if (origUrl.isNotEmpty()) {
            labels += if (origDirect.isNotBlank()) "原画直连 (PC 高速)" else "原画直连 (TV 302)"
            urls += origUrl
            keys += "original"
        }
        info?.transcodes?.forEach { tc ->
            val tcUrl = pickTranscodeUrl(tc)
            if (tcUrl.isNotBlank()) {
                labels += tc.label.ifBlank { tc.resolution } + if (tc.stream302Url.isNotBlank()) " · 302" else if (tc.m3u8Url.isNotBlank()) " · HLS" else ""
                urls += tcUrl
                keys += tc.resolution
            }
        }
        if (labels.isEmpty()) {
            Toast.makeText(this, "尚未获取到片源信息", Toast.LENGTH_SHORT).show()
            return
        }
        val tracks = labels.mapIndexed { idx, label ->
            TrackItem(
                id = keys[idx],
                kind = TrackKind.VIDEO,
                groupIndex = 0,
                trackIndex = idx,
                displayName = label,
                selected = keys[idx] == currentQualityKey
            )
        }
        TrackBottomSheet.show(
            activity = this,
            title = getString(com.mooncast.player.R.string.player_quality),
            tracks = tracks,
            onSelected = { item ->
                val idx = keys.indexOf(item.id)
                if (idx >= 0) switchQuality(urls[idx], keys[idx])
            }
        )
    }

    private fun showEpisodePicker() {
        if (episodeList.isEmpty()) {
            Toast.makeText(this, "没有可切换的选集", Toast.LENGTH_SHORT).show()
            return
        }
        val versionHints = Regex("""(?i)(4k|dv|hdr|粤语|\.mkv|\.mp4)""")
        val multiVersion = episodeList.size <= 6 &&
            episodeList.any { ep ->
                val name = ep.fileName.ifBlank { ep.episodeName.ifBlank { ep.title } }
                versionHints.containsMatchIn(name)
            }
        val items = episodeList.mapIndexed { idx, ep ->
            val display = if (multiVersion) {
                ep.fileName.ifBlank { ep.episodeName.ifBlank { ep.title } }
            } else {
                ep.episodeName.ifBlank { ep.title }
            }
            EpisodeItem(id = idx.toString(), title = display, selected = idx == currentIndex)
        }
        val landscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        val span = when {
            multiVersion -> 1
            landscape -> 5
            else -> 4
        }
        EpisodeSheet.show(
            activity = this,
            episodes = items,
            spanCount = span,
            onPicked = { item ->
                val idx = item.id.toIntOrNull() ?: -1
                if (idx in episodeList.indices) switchToEpisode(idx)
            }
        )
    }

    private fun adoptAndLoadSubtitle(cand: OnlineSubtitleCandidate) {
        lifecycleScope.launch {
            runCatching {
                val adopted = api.adoptOnlineSubtitle(
                    candidate = cand,
                    title = launchArgs.title,
                    filename = playInfo?.fileName.orEmpty()
                )
                val ext = adopted.ext.ifBlank { "srt" }
                val subFile = File(cacheDir, "sub_${adopted.id}_${System.currentTimeMillis()}.$ext")
                subFile.writeText(adopted.content, Charsets.UTF_8)
                ExternalSubSource(
                    url = subFile.toURI().toString(),
                    title = adopted.subtitleName.ifBlank { cand.name },
                    localFilePath = subFile.absolutePath
                )
            }.onSuccess { extSub ->
                externalSubs += extSub
                engine?.addExternalSubtitle(extSub)
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    "已挂载外挂字幕：${extSub.title}",
                    Toast.LENGTH_SHORT
                ).show()
            }.onFailure { err ->
                Toast.makeText(
                    this@MoonCastPlayerActivity,
                    "采纳字幕失败：${err.message}",
                    Toast.LENGTH_SHORT
                ).show()
            }
        }
    }

    private fun isDecoderFailure(message: String): Boolean {
        val lower = message.lowercase()
        return lower.contains("error_code_decoding_failed") ||
            lower.contains("decoder failed") ||
            lower.contains("mediacodecvideorenderer") ||
            lower.contains("decoder_init_failed") ||
            lower.contains("mediacodecrenderer")
    }

    private fun displayTitle(): String {
        return if (currentEpisodeName.isBlank()) currentTitle else "$currentTitle · $currentEpisodeName"
    }

    private fun hasPrev(): Boolean = currentIndex > 0 && episodeList.size > 1
    private fun hasNext(): Boolean =
        episodeList.size > 1 && currentIndex + 1 in episodeList.indices

    private fun setupBackHandling() {
        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                finishWithResult()
            }
        })
    }

    private fun finishWithResult() {
        if (exitInProgress || isFinishing) return
        exitInProgress = true
        persistPlayerPrefs()
        val posSec = (engine?.getCurrentPositionMs() ?: 0L) / 1000.0
        val durSec = (engine?.getDurationMs() ?: 0L) / 1000.0
        val key = launchArgs.mediaKey
        historySavedOnExit = true
        setResult(
            RESULT_OK,
            Intent().apply {
                putExtra(RESULT_MEDIA_KEY, key)
                putExtra(RESULT_POSITION_SEC, posSec)
                putExtra(RESULT_DURATION_SEC, durSec)
                putExtra(RESULT_EPISODE_NAME, currentEpisodeName)
                putExtra(RESULT_SESSION_ID, activeSessionId.ifBlank { launchArgs.sessionId })
            }
        )
        if (key.isNotBlank() && posSec > 0.0) {
            val shareUrl = launchArgs.shareUrl
            val sharePwd = launchArgs.sharePwd
            val shareFid = currentShareFid()
            lifecycleScope.launch {
                try {
                    withTimeoutOrNull(1500) {
                        api.upsertHistory(
                            mediaKey = key,
                            title = launchArgs.title,
                            quarkFid = currentFid,
                            episodeName = currentEpisodeName,
                            positionSec = posSec,
                            durationSec = durSec,
                            posterPath = launchArgs.posterPath,
                            shareUrl = shareUrl,
                            sharePwd = sharePwd,
                            shareFid = shareFid
                        )
                    }
                } finally {
                    destroyPreviewOnExit()
                    finish()
                }
            }
        } else {
            destroyPreviewOnExit()
            finish()
        }
    }

    override fun onPictureInPictureModeChanged(
        isInPictureInPictureMode: Boolean,
        newConfig: Configuration
    ) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig)
        hudContainer.visibility = if (isInPictureInPictureMode) View.GONE else View.VISIBLE
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && engineSwitching) {
            return true
        }
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.dispatchKeyEvent(event)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.onKeyDown(keyCode, event)
    }

    override fun onKeyUp(keyCode: Int, event: KeyEvent): Boolean {
        if (BuildConfig.IS_TV && tvHud?.onKeyEvent(event) == true) {
            return true
        }
        return super.onKeyUp(keyCode, event)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) enterImmersiveMode()
    }

    override fun onUserLeaveHint() {
        super.onUserLeaveHint()
        if (!BuildConfig.IS_TV && engine?.isPlaying() == true) {
            runCatching {
                val params = PictureInPictureParams.Builder()
                    .setAspectRatio(Rational(16, 9))
                    .build()
                enterPictureInPictureMode(params)
            }
        }
    }

    private fun attachRoomHudIfNeeded() {
        // 房间常驻左上角浮层已移除，避免全屏播放时遮挡画面；roomSync 同步逻辑保持不变。
    }

    private fun currentRoomEpisodeId(): Long {
        return episodeList.getOrNull(currentIndex)?.episodeId?.takeIf { it > 0L }
            ?: launchArgs.episodeId
    }

    private fun updateRoomHud(count: Int, max: Int) {
        roomMemberLabel = "$count/$max"
    }

    private fun startRoomSync() {
        roomSync = RoomSyncManager(
            prefs = prefs,
            roomId = launchArgs.roomId,
            client = api.httpClient,
            scope = lifecycleScope,
            initialIsHost = launchArgs.isHost,
            initialAllowMemberControl = launchArgs.allowMemberControl,
            currentUserId = launchArgs.currentUserId,
            callbacks = object : RoomSyncManager.Callbacks {
                override fun onMemberCount(count: Int, max: Int) = updateRoomHud(count, max)

                override fun onPermissionChanged(allowMemberControl: Boolean, isHost: Boolean) {
                    val parts = roomMemberLabel.split("/")
                    val c = parts.getOrNull(0)?.toIntOrNull() ?: 1
                    val m = parts.getOrNull(1)?.toIntOrNull() ?: 5
                    updateRoomHud(c, m)
                    if (!isHost) {
                        val tip = if (allowMemberControl) "房主已开启成员控制" else "房主已关闭成员控制"
                        Toast.makeText(this@MoonCastPlayerActivity, tip, Toast.LENGTH_SHORT).show()
                    }
                }

                override fun onApplyRemoteState(
                    playing: Boolean,
                    positionSec: Double,
                    playbackRate: Double,
                    episodeId: Long,
                    isHeartbeat: Boolean
                ) {
                    if (episodeId > 0L) {
                        val idx = episodeList.indexOfFirst { it.episodeId == episodeId }
                        if (idx >= 0 && idx != currentIndex) {
                            roomRemoteSwitching = true
                            switchToEpisode(idx)
                            uiHandler.postDelayed({ roomRemoteSwitching = false }, 1200L)
                            return
                        }
                    }
                    if (isHeartbeat && roomBuffering) return

                    val eng = engine ?: return
                    val localSec = eng.getCurrentPositionMs() / 1000.0
                    val diff = positionSec - localSec
                    val absDiff = kotlin.math.abs(diff)

                    roomLastPlaying = playing
                    if (playing && !eng.isPlaying()) {
                        eng.play()
                    } else if (!playing && eng.isPlaying()) {
                        eng.pause()
                    }

                    if (isHeartbeat) {
                        if (absDiff >= 3.0) {
                            eng.seekTo((positionSec * 1000).toLong().coerceAtLeast(0L))
                        } else if (absDiff >= 0.8 && playing && !roomCatchingUp) {
                            roomCatchingUp = true
                            val nudge = if (diff > 0) 1.03f else 0.97f
                            eng.setSpeed((playbackRate.toFloat() * nudge).coerceIn(0.5f, 2.5f))
                            uiHandler.postDelayed({
                                engine?.setSpeed(playbackRate.toFloat())
                                roomCatchingUp = false
                            }, 3500L)
                        }
                    } else {
                        if (!roomCatchingUp) {
                            eng.setSpeed(playbackRate.toFloat())
                        }
                        if (absDiff >= 0.35) {
                            eng.seekTo((positionSec * 1000).toLong().coerceAtLeast(0L))
                        }
                    }
                }

                override fun onDissolved(reason: String) {
                    Toast.makeText(this@MoonCastPlayerActivity, "房间已解散", Toast.LENGTH_SHORT).show()
                    finishWithResult()
                }

                override fun onError(message: String) {
                    Toast.makeText(this@MoonCastPlayerActivity, message, Toast.LENGTH_SHORT).show()
                }
            }
        ).also { it.start() }

        roomMonitorJob?.cancel()
        roomMonitorJob = lifecycleScope.launch {
            var lastPosSec: Double? = null
            var lastWallMs = System.currentTimeMillis()
            var lastSeekReportMs = 0L
            var lastHeartbeatMs = 0L
            var lastSpeed = prefs.playbackSpeed
            while (isActive) {
                delay(500L)
                val rs = roomSync ?: continue
                val eng = engine ?: continue
                val now = System.currentTimeMillis()
                val curPosSec = eng.getCurrentPositionMs() / 1000.0
                val isPlayingNow = eng.isPlaying()
                val curSpeed = prefs.playbackSpeed
                val epId = currentRoomEpisodeId()

                if (!rs.isApplyingRemote() && !roomBuffering && rs.canControl() && epId > 0L) {
                    val prev = lastPosSec
                    if (prev != null) {
                        val dt = ((now - lastWallMs).coerceAtLeast(0L)) / 1000.0
                        val expectedStep = if (isPlayingNow) dt * curSpeed else 0.0
                        val jump = kotlin.math.abs(curPosSec - prev - expectedStep)
                        if (jump > 2.2 && now - lastSeekReportMs > 700L) {
                            lastSeekReportMs = now
                            rs.publishLocalState(isPlayingNow, curPosSec, curSpeed.toDouble(), epId, "seek")
                        }
                    }
                    if (!roomCatchingUp && kotlin.math.abs(curSpeed - lastSpeed) > 0.04f) {
                        lastSpeed = curSpeed
                        rs.publishLocalState(isPlayingNow, curPosSec, curSpeed.toDouble(), epId, "rate")
                    }
                    if (rs.isHost && isPlayingNow && now - lastHeartbeatMs >= 8000L) {
                        lastHeartbeatMs = now
                        rs.publishLocalState(true, curPosSec, curSpeed.toDouble(), epId, "heartbeat")
                    }
                }
                lastPosSec = curPosSec
                lastWallMs = now
            }
        }
    }

    override fun onDestroy() {
        roomMonitorJob?.cancel()
        roomMonitorJob = null
        roomSync?.stop()
        roomSync = null
        persistPlayerPrefs()
        if (!historySavedOnExit) {
            snapshotHistoryIndependent()
        }
        if (!isChangingConfigurations) {
            destroyPreviewOnExit()
        }
        uiHandler.removeCallbacksAndMessages(null)
        episodeLoadJob?.cancel()
        streamLoadJob?.cancel()
        switchToast?.cancel()
        switchToast = null
        historyJob?.cancel()
        heartbeatJob?.cancel()
        hud?.release()
        engine?.listener = null
        engine?.release()
        engine = null
        LocalMultiThreadProxy.onSpeed = null
        LocalMultiThreadProxy.clear()
        super.onDestroy()
    }

    companion object {
        const val EXTRA_ARGS = "mooncast_player_args"
        const val EXTRA_FID = "mooncast_fid"
        const val EXTRA_TITLE = "mooncast_title"

        const val RESULT_MEDIA_KEY = "mediaKey"
        const val RESULT_POSITION_SEC = "positionSec"
        const val RESULT_DURATION_SEC = "durationSec"
        const val RESULT_EPISODE_NAME = "episodeName"
        const val RESULT_SESSION_ID = "sessionId"
        private val VIDEO_EXTENSIONS = setOf("mp4", "mkv", "avi", "ts", "mov", "webm", "flv", "m2ts", "wmv", "rmvb")

        internal data class EpisodeSwitchPlan(
            val rawFid: String,
            val shareFid: String,
            val effectiveShareFid: String,
            val forceShareSwitch: Boolean,
            val initialCurrentFid: String
        )

        internal fun buildEpisodeSwitchPlan(
            mode: String,
            ep: PlayerEpisodeArg?,
            index: Int,
            previousIndex: Int,
            previousFid: String,
            launchFid: String,
            isExplicitSwitch: Boolean
        ): EpisodeSwitchPlan {
            val activeFid = previousFid.ifBlank { launchFid }
            val rawFid = if (isExplicitSwitch) {
                ep?.fid.orEmpty().trim()
            } else {
                ep?.fid?.trim()?.ifBlank { if (index == previousIndex) previousFid else "" }
                    ?: previousFid
            }
            val shareFid = ep?.shareFid.orEmpty().trim()
            val effectiveShareFid = shareFid.ifBlank {
                if (mode == "preview" && (!isExplicitSwitch || (rawFid != previousFid && rawFid != activeFid))) {
                    rawFid
                } else {
                    ""
                }
            }
            val forceShareSwitch = mode == "preview" &&
                shareFid.isNotBlank() &&
                (rawFid.isBlank() ||
                    rawFid == shareFid ||
                    (isExplicitSwitch && (rawFid == previousFid || rawFid == activeFid)))
            val initialCurrentFid = if (forceShareSwitch) "" else rawFid
            return EpisodeSwitchPlan(
                rawFid = rawFid,
                shareFid = shareFid,
                effectiveShareFid = effectiveShareFid,
                forceShareSwitch = forceShareSwitch,
                initialCurrentFid = initialCurrentFid
            )
        }

        fun start(context: Context, args: PlayerLaunchArgs) {
            context.startActivity(
                Intent(context, MoonCastPlayerActivity::class.java).apply {
                    putExtra(EXTRA_ARGS, args)
                    if (context !is android.app.Activity) {
                        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    }
                }
            )
        }

        fun startForResult(
            activity: android.app.Activity,
            launcher: ActivityResultLauncher<Intent>,
            args: PlayerLaunchArgs
        ) {
            launcher.launch(
                Intent(activity, MoonCastPlayerActivity::class.java).apply {
                    putExtra(EXTRA_ARGS, args)
                }
            )
        }
    }
}
