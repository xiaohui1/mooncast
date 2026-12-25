package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.View
import android.widget.Button
import android.widget.ImageView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.api.MediaItem
import com.mooncast.app.tv.adapter.TvEpisodeAdapter
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

/** 大屏详情：海报、评分简介、播放/续播、选集网格。播放走 MoonCastPlayerActivity。 */
class TvDetailActivity : AppCompatActivity() {

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(com.mooncast.app.tv.TvDisplayScale.wrap(newBase))
    }

    private val services by lazy { tvServices() }

    private lateinit var poster: ImageView
    private lateinit var titleView: TextView
    private lateinit var metaView: TextView
    private lateinit var overviewView: TextView
    private lateinit var playBtn: Button
    private lateinit var backBtn: Button
    private lateinit var episodesLabel: TextView
    private lateinit var episodeGrid: VerticalGridView
    private lateinit var status: TextView

    private val episodeAdapter = TvEpisodeAdapter { _, index -> playAt(index, resume = false) }

    private var item: MediaItem? = null
    private var subtitles: List<CloudSubtitle> = emptyList()
    private var resumeSec = 0.0
    private var resumeIndex = 0

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_detail)
        fadeInContent()
        applyTvInsets(findViewById(R.id.detail_root))

        poster = findViewById(R.id.detail_poster)
        titleView = findViewById(R.id.detail_title)
        metaView = findViewById(R.id.detail_meta)
        overviewView = findViewById(R.id.detail_overview)
        playBtn = findViewById(R.id.detail_play)
        backBtn = findViewById(R.id.detail_back)
        episodesLabel = findViewById(R.id.detail_episodes_label)
        episodeGrid = findViewById(R.id.detail_episodes)
        status = findViewById(R.id.detail_status)

        TvFocus.bindCyclicButtons(listOf(playBtn, backBtn))
        backBtn.setOnClickListener { finish() }
        playBtn.setOnClickListener { playAt(resumeIndex, resume = true) }

        TvFocus.setupLeanbackGridFit(
            episodeGrid,
            itemWidthPx = resources.getDimensionPixelSize(R.dimen.tv_detail_episode_width),
            spacingPx = resources.getDimensionPixelSize(R.dimen.tv_page_padding_bottom),
            maxColumns = resources.getInteger(R.integer.tv_episode_columns)
        )
        episodeGrid.adapter = episodeAdapter

        val id = intent.getLongExtra(EXTRA_ID, 0L)
        if (id <= 0L) {
            tvToast("无效的影片")
            finish()
            return
        }
        load(id)
        playBtn.requestFocus()
    }

    /** 重试或重复进入时，只认最后一次加载结果。 */
    private var loadGeneration = 0

    private fun load(id: Long) {
        val generation = ++loadGeneration
        showStatus("正在加载详情…")
        lifecycleScope.launch {
            runCatching {
                coroutineScope {
                    // 详情 / 字幕 / 观看记录互不依赖，并发拉取
                    val detailDeferred = async { services.api.getLibraryItem(id) }
                    val subsDeferred = async {
                        runCatching { services.api.getLibrarySubtitles(id) }.getOrNull().orEmpty()
                    }
                    val histDeferred = async {
                        runCatching { services.api.listHistory() }.getOrNull().orEmpty()
                            .firstOrNull { it.mediaKey == "lib:$id" || it.mediaKey == "library:$id" }
                    }
                    Triple(detailDeferred.await(), subsDeferred.await(), histDeferred.await())
                }
            }.onSuccess { (full, subs, hist) ->
                if (generation != loadGeneration) return@onSuccess
                item = full
                subtitles = subs
                if (hist != null) {
                    resumeSec = hist.positionSec
                    resumeIndex = full.episodes.indexOfFirst { it.quarkFid == hist.quarkFid }
                        .takeIf { it >= 0 } ?: 0
                }
                bind(full)
                hideStatus()
            }.onFailure { err ->
                if (generation != loadGeneration) return@onFailure
                showStatus(err.message ?: getString(R.string.tv_retry))
                status.setOnClickListener { load(id) }
                status.requestFocus()
            }
        }
    }

    private fun bind(full: MediaItem) {
        titleView.text = full.title
        poster.loadTvPoster(full.posterPath)
        val rating = ratingText(full.rating)
        metaView.text = listOfNotNull(
            full.year.takeIf { it.isNotBlank() },
            full.genres.takeIf { it.isNotBlank() }?.replace(",", " / "),
            rating.takeIf { it.isNotBlank() }?.let { "★ $it" }
        ).joinToString(" · ")
        overviewView.text = full.overview.ifBlank { "暂无简介" }

        val hasEpisodes = full.episodes.isNotEmpty()
        episodesLabel.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        episodeGrid.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        val selIdx = if (resumeIndex in full.episodes.indices && resumeSec > 0.0) resumeIndex else -1
        episodeAdapter.submit(full.episodes, selIdx)
        if (selIdx > 0) {
            episodeGrid.post { episodeGrid.scrollToPosition(selIdx) }
        }

        playBtn.isEnabled = hasEpisodes
        playBtn.text = if (resumeSec > 5) getString(R.string.tv_resume) else getString(R.string.tv_play)
        if (!hasEpisodes) {
            playBtn.setOnClickListener { tvToast(getString(R.string.tv_no_episodes)) }
        }
        episodesLabel.text = getString(R.string.tv_episodes) + "（${full.episodes.size}）"
    }

    private fun playAt(index: Int, resume: Boolean) {
        val full = item ?: return
        if (full.episodes.isEmpty()) {
            tvToast(getString(R.string.tv_no_episodes))
            return
        }
        playLibraryItem(this, full, index, if (resume) resumeSec else 0.0, subtitles)
    }

    private fun showStatus(msg: String) {
        status.visibility = View.VISIBLE
        status.text = msg
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.setOnClickListener(null)
    }

    companion object {
        private const val EXTRA_ID = "media_id"

        fun start(context: Context, mediaId: Long) {
            context.startActivity(
                Intent(context, TvDetailActivity::class.java).putExtra(EXTRA_ID, mediaId)
            )
        }
    }
}
