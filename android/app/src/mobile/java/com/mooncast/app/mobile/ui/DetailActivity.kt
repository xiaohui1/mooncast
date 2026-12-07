package com.mooncast.app.mobile.ui

import android.content.Context
import android.content.Intent
import android.graphics.RenderEffect
import android.graphics.Shader
import android.os.Build
import android.os.Bundle
import android.view.View
import android.widget.ImageButton
import android.widget.ImageView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.GridLayoutManager
import androidx.recyclerview.widget.RecyclerView
import com.google.android.material.button.MaterialButton
import com.mooncast.app.R
import com.mooncast.app.api.CloudSubtitle
import com.mooncast.app.api.MediaItem
import com.mooncast.app.mobile.bindStatus
import com.mooncast.app.mobile.loadPoster
import com.mooncast.app.mobile.mobileServices
import com.mooncast.app.mobile.ratingText
import com.mooncast.app.mobile.toast
import com.mooncast.app.mobile.ui.adapter.EpisodeAdapter
import com.mooncast.app.mobile.ui.adapter.GridSpacingDecoration
import com.mooncast.app.ui.WindowInsetsApplier
import kotlinx.coroutines.launch

/** 原生影片详情：模糊海报头图避让状态栏、评分简介、播放/续播、选集网格。 */
class DetailActivity : AppCompatActivity() {

    private val services by lazy { mobileServices() }

    private lateinit var backdrop: ImageView
    private lateinit var poster: ImageView
    private lateinit var titleView: TextView
    private lateinit var toolbarTitle: TextView
    private lateinit var ratingView: TextView
    private lateinit var yearView: TextView
    private lateinit var genresView: TextView
    private lateinit var overviewView: TextView
    private lateinit var overviewToggle: TextView
    private lateinit var playBtn: MaterialButton
    private lateinit var episodeGrid: RecyclerView
    private lateinit var episodesLabel: TextView
    private lateinit var status: View

    private val episodeAdapter = EpisodeAdapter { _, index -> playAt(index, resume = false) }

    private var item: MediaItem? = null
    private var subtitles: List<CloudSubtitle> = emptyList()
    private var resumeSec = 0.0
    private var resumeIndex = 0
    private var overviewExpanded = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_detail)

        val inset = findViewById<View>(R.id.detail_inset)
        WindowInsetsApplier.apply(this, inset, lightBars = true)

        backdrop = findViewById(R.id.detail_backdrop)
        poster = findViewById(R.id.detail_poster)
        titleView = findViewById(R.id.detail_title)
        toolbarTitle = findViewById(R.id.detail_toolbar_title)
        ratingView = findViewById(R.id.detail_rating)
        yearView = findViewById(R.id.detail_year)
        genresView = findViewById(R.id.detail_genres)
        overviewView = findViewById(R.id.detail_overview)
        overviewToggle = findViewById(R.id.btn_overview_toggle)
        playBtn = findViewById(R.id.btn_play)
        episodeGrid = findViewById(R.id.episode_grid)
        episodesLabel = findViewById(R.id.episodes_label)
        status = findViewById(R.id.detail_status)

        findViewById<ImageButton>(R.id.btn_back).setOnClickListener { finish() }
        playBtn.setOnClickListener { playAt(resumeIndex, resume = true) }
        overviewToggle.setOnClickListener { toggleOverview() }

        val gap = resources.getDimensionPixelSize(R.dimen.mobile_grid_gap)
        episodeGrid.layoutManager = GridLayoutManager(this, 5)
        episodeGrid.adapter = episodeAdapter
        episodeGrid.addItemDecoration(GridSpacingDecoration(5, gap))

        val id = intent.getLongExtra(EXTRA_ID, 0L)
        if (id <= 0L) {
            toast("无效的影片")
            finish()
            return
        }
        load(id)
    }

    private fun load(id: Long) {
        bindStatus(status, loading = true)
        lifecycleScope.launch {
            runCatching {
                val full = services.api.getLibraryItem(id)
                val subs = runCatching { services.api.getLibrarySubtitles(id) }.getOrNull().orEmpty()
                val hist = runCatching { services.api.listHistory() }.getOrNull().orEmpty()
                    .firstOrNull { it.mediaKey == "lib:$id" || it.mediaKey == "library:$id" }
                Triple(full, subs, hist)
            }.onSuccess { (full, subs, hist) ->
                item = full
                subtitles = subs
                if (hist != null) {
                    resumeSec = hist.positionSec
                    resumeIndex = full.episodes.indexOfFirst { it.quarkFid == hist.quarkFid }
                        .takeIf { it >= 0 } ?: 0
                }
                bind(full)
                bindStatus(status, loading = false)
            }.onFailure { err ->
                bindStatus(status, loading = false, message = err.message ?: getString(R.string.mobile_retry)) {
                    load(id)
                }
            }
        }
    }

    private fun bind(full: MediaItem) {
        titleView.text = full.title
        toolbarTitle.text = full.title
        poster.loadPoster(full.posterPath)
        val header = full.backdropPath.ifBlank { full.posterPath }
        backdrop.loadPoster(header)
        applyBlur(backdrop)
        val rating = ratingText(full.rating)
        ratingView.text = rating.ifBlank { "—" }
        yearView.text = full.year
        genresView.text = full.genres.replace(",", " / ")
        overviewView.text = full.overview.ifBlank { "暂无简介" }
        overviewToggle.visibility = if (full.overview.length > 80) View.VISIBLE else View.GONE

        val hasEpisodes = full.episodes.isNotEmpty()
        episodesLabel.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        episodeGrid.visibility = if (hasEpisodes) View.VISIBLE else View.GONE
        val selIdx = if (resumeIndex in full.episodes.indices && resumeSec > 0.0) resumeIndex else -1
        episodeAdapter.submit(full.episodes, selIdx)
        if (selIdx > 0) {
            episodeGrid.post { episodeGrid.scrollToPosition(selIdx) }
        }

        playBtn.isEnabled = hasEpisodes
        playBtn.text = if (resumeSec > 5) getString(R.string.mobile_resume) else getString(R.string.mobile_play)
        if (!hasEpisodes) {
            playBtn.setOnClickListener { toast(getString(R.string.mobile_no_episodes)) }
        }
    }

    private fun applyBlur(target: ImageView) {
        if (Build.VERSION.SDK_INT >= 31) {
            target.setRenderEffect(
                RenderEffect.createBlurEffect(48f, 48f, Shader.TileMode.CLAMP)
            )
        }
        target.alpha = 0.55f
    }

    private fun toggleOverview() {
        overviewExpanded = !overviewExpanded
        overviewView.maxLines = if (overviewExpanded) Integer.MAX_VALUE else 3
        overviewToggle.text = getString(if (overviewExpanded) R.string.mobile_collapse else R.string.mobile_expand)
    }

    private fun playAt(index: Int, resume: Boolean) {
        val full = item ?: return
        if (full.episodes.isEmpty()) {
            toast(getString(R.string.mobile_no_episodes))
            return
        }
        val pos = if (resume) resumeSec else 0.0
        playLibraryItem(this, full, index, pos, subtitles)
    }

    companion object {
        private const val EXTRA_ID = "media_id"

        fun start(context: Context, mediaId: Long) {
            context.startActivity(
                Intent(context, DetailActivity::class.java).putExtra(EXTRA_ID, mediaId)
            )
        }
    }
}
