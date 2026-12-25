package com.mooncast.app.tv

import android.graphics.RenderEffect
import android.graphics.Shader
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.KeyEvent
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.view.animation.PathInterpolator
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.widget.NestedScrollView
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import androidx.leanback.widget.HorizontalGridView
import com.mooncast.app.R
import com.mooncast.app.api.DoubanItem
import com.mooncast.app.api.DoubanTab
import com.mooncast.app.tv.adapter.TvPosterAdapter
import com.mooncast.app.tv.widget.HomeFocusHost
import com.mooncast.app.tv.widget.TvFocusCard
import coil.load
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.abs

/**
 * 首页（MarcoMovie 风）：
 *  1) 整屏背景铺当前「热门发现」大图；
 *  2) 向下滚动时背景渐变为毛玻璃（模糊层 alpha 随滚动升高）；
 *  3) 每个豆瓣 tab 是一个独立分区，分区内**左右横滑**（不是上下滑）。
 *
 * 上下移动不做默认焦点搜索，而是由 [HomeFocusHost] 把按键交给 [handleVertical]，
 * 按「分区索引 + 列」显式切焦点并把目标分区标题滚到视口顶部附近。
 */
class TvHomeFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var root: HomeFocusHost
    private lateinit var scroll: NestedScrollView
    private lateinit var bg: ImageView
    private lateinit var bgBlur: ImageView
    private lateinit var scrim: View
    private lateinit var rowsBox: LinearLayout
    private lateinit var status: TextView

    private lateinit var heroCard: View
    private lateinit var heroContent: View
    private lateinit var heroTag: TextView
    private lateinit var heroTitle: TextView
    private lateinit var heroYear: TextView
    private lateinit var heroMeta: TextView
    private lateinit var heroRating: TextView
    private lateinit var heroCast: TextView
    private lateinit var heroDetail: TextView
    private lateinit var heroIndicators: LinearLayout

    /** 一个横滑分区：标题 + 左右滑的海报行。 */
    private class Section(
        val tab: DoubanTab,
        val container: View,
        val grid: HorizontalGridView,
        val adapter: TvPosterAdapter
    )

    private val sections = mutableListOf<Section>()

    private var heroItems: List<DoubanItem> = emptyList()
    private var heroIndex = 0
    private var heroItem: DoubanItem? = null
    private var heroSectionName: String = ""
    private var generation = 0
    private var hasBlurLayer = false
    private var lastShift = -1f
    /** 顶部导航（在 Activity 里）：滚动到底后跟随淡出，和参考图一致。 */
    private var navView: View? = null

    private val heroHandler = Handler(Looper.getMainLooper())
    private val autoAdvance = object : Runnable {
        override fun run() {
            if (heroItems.size > 1) showHero(heroIndex + 1)
        }
    }

    override fun onCreateView(
        inflater: LayoutInflater,
        container: ViewGroup?,
        savedInstanceState: Bundle?
    ): View = inflater.inflate(R.layout.fragment_tv_home, container, false)

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        root = view as HomeFocusHost
        scroll = view.findViewById(R.id.home_scroll)
        bg = view.findViewById(R.id.home_bg)
        bgBlur = view.findViewById(R.id.home_bg_blur)
        scrim = view.findViewById(R.id.home_scrim)
        rowsBox = view.findViewById(R.id.home_rows)
        status = view.findViewById(R.id.home_status)
        heroCard = view.findViewById(R.id.home_hero_card)
        heroContent = view.findViewById(R.id.home_hero_content)
        heroTag = view.findViewById(R.id.home_hero_tag)
        heroTitle = view.findViewById(R.id.home_hero_title)
        heroYear = view.findViewById(R.id.home_hero_year)
        heroMeta = view.findViewById(R.id.home_hero_meta)
        heroRating = view.findViewById(R.id.home_hero_rating)
        heroCast = view.findViewById(R.id.home_hero_cast)
        heroDetail = view.findViewById(R.id.home_hero_detail)
        heroIndicators = view.findViewById(R.id.home_hero_indicators)

        // Hero 是通栏：不画白框、不放大（整屏被框住很笨重，放大还会溢出屏幕）
        (heroCard as? TvFocusCard)?.let {
            it.focusScaleX = 1f
            it.focusScaleY = 1f
            it.showFocusFrame = false
        }
        heroCard.setOnKeyListener { _, keyCode, event ->
            if (event.action != KeyEvent.ACTION_DOWN) return@setOnKeyListener false
            when (keyCode) {
                KeyEvent.KEYCODE_DPAD_LEFT -> {
                    showHero(heroIndex - 1)
                    true
                }
                KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    showHero(heroIndex + 1)
                    true
                }
                else -> false
            }
        }
        heroCard.setOnClickListener { openCurrentHero() }
        heroDetail.setOnClickListener { openCurrentHero() }
        // Hero 不画焦点框也不放大，靠「详情」按钮轻微放大来提示焦点在这里
        heroCard.setOnFocusChangeListener { _, hasFocus ->
            val scale = if (hasFocus) HERO_ACTION_FOCUS_SCALE else 1f
            heroDetail.animate().scaleX(scale).scaleY(scale).setDuration(HERO_TEXT_MS).start()
            heroDetail.alpha = if (hasFocus) 1f else 0.88f
        }
        heroDetail.alpha = 0.88f

        root.onVerticalKey = { down -> handleVertical(down) }

        scroll.setOnScrollChangeListener(
            androidx.core.widget.NestedScrollView.OnScrollChangeListener { _, _, scrollY, _, _ ->
                applyBackdropShift(scrollY)
            }
        )
        setupBlurLayer()
        navView = activity?.findViewById(R.id.tv_rail)

        reload()
    }

    override fun onStart() {
        super.onStart()
        scheduleAutoAdvance()
    }

    override fun onStop() {
        heroHandler.removeCallbacks(autoAdvance)
        super.onStop()
    }

    override fun onDestroyView() {
        heroHandler.removeCallbacks(autoAdvance)
        root.onVerticalKey = null
        heroContent.animate().cancel()
        bg.animate().cancel()
        bgBlur.animate().cancel()
        // 导航栏是 Activity 的，离开首页时要恢复，否则切到影库后顶栏还是透明的
        navView?.alpha = 1f
        navView = null
        super.onDestroyView()
    }

    // ==================== 背景：清晰 → 毛玻璃 ====================

    /** 模糊层只在 API 31+ 可用（RenderEffect）；低版本退化成「只压暗」，不显示重复的清晰图。 */
    private fun setupBlurLayer() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            val radius = resources.getDimension(R.dimen.tv_home_bg_blur_radius)
            bgBlur.setRenderEffect(
                RenderEffect.createBlurEffect(radius, radius, Shader.TileMode.CLAMP)
            )
            bgBlur.alpha = 0f
            hasBlurLayer = true
        } else {
            bgBlur.visibility = View.GONE
            hasBlurLayer = false
        }
    }

    /**
     * 滚动位移 → 模糊程度。hero 高度的 70% 作为满模糊的距离，
     * 这样滚到第一个分区完全展开时背景已经彻底糊掉，和参考图一致。
     */
    private fun applyBackdropShift(scrollY: Int) {
        val span = (resources.getDimension(R.dimen.tv_home_hero_height) * 0.7f).coerceAtLeast(1f)
        val shift = (scrollY / span).coerceIn(0f, 1f)
        if (lastShift >= 0f && abs(shift - lastShift) < 0.02f) return
        lastShift = shift
        if (hasBlurLayer) {
            bgBlur.alpha = shift
            // 模糊后对比度会掉，压暗层跟着加一点，保证卡片和标题始终压得住
            scrim.alpha = 0.86f + 0.14f * shift
        } else {
            scrim.alpha = 0.86f + 0.14f * shift + 0.18f * shift
        }
        // 参考图滚下去之后顶部导航是收起的：只留分区标题，画面更干净
        navView?.let { nav ->
            nav.alpha = if (nav.hasFocus()) 1f else (1f - shift * 1.6f).coerceIn(0f, 1f)
        }
    }

    // ==================== 数据 ====================

    fun reload() {
        if (!isAdded) return
        val api = host.services.api
        val gen = ++generation
        showStatus(getString(R.string.tv_loading_home))
        viewLifecycleOwner.lifecycleScope.launch {
            val result = runCatching { api.doubanHome() }
            if (!isAdded || gen != generation) return@launch
            val home = result.getOrNull()
            if (home == null) {
                showStatus(result.exceptionOrNull()?.message ?: getString(R.string.tv_retry))
                status.setOnClickListener { reload() }
                return@launch
            }
            val firstItems = filterItems(home.items)
            buildSections(home.tabs)
            bindHero(firstItems, home.tabs.firstOrNull()?.name.orEmpty())
            fillSection(0, firstItems)
            if (firstItems.isEmpty() && sections.size <= 1) {
                showStatus(getString(R.string.tv_library_empty))
            } else {
                hideStatus()
            }
            loadRemainingSections(gen)
        }
    }

    /**
     * 分区逐个顺序加载：服务端豆瓣接口有 IP 限流（突发 5 次），并发拉 6 个分区会被 429。
     * 首个分区直接用 /douban/home 已经带回的数据，其余按节奏补。
     */
    private suspend fun loadRemainingSections(gen: Int) {
        val api = host.services.api
        for (i in 1 until sections.size) {
            delay(SECTION_LOAD_GAP_MS)
            if (!isAdded || gen != generation) return
            val tab = sections[i].tab
            var items = runCatching { api.doubanCategory(tab.id) }.getOrNull()
            if (items.isNullOrEmpty()) {
                delay(SECTION_RETRY_GAP_MS)
                if (!isAdded || gen != generation) return
                items = runCatching { api.doubanCategory(tab.id) }.getOrNull()
            }
            if (!items.isNullOrEmpty()) fillSection(i, filterItems(items))
        }
    }

    private fun fillSection(index: Int, items: List<DoubanItem>) {
        val section = sections.getOrNull(index) ?: return
        section.adapter.submit(items.toPosters())
    }

    private fun buildSections(tabs: List<DoubanTab>) {
        rowsBox.removeAllViews()
        sections.clear()
        if (tabs.isEmpty()) return
        val inflater = LayoutInflater.from(requireContext())
        val spacing = resources.getDimensionPixelSize(R.dimen.tv_home_row_item_gap)
        val rowHeight = resources.getDimensionPixelSize(R.dimen.tv_home_row_height)
        val gap = resources.getDimensionPixelSize(R.dimen.tv_home_row_gap)
        tabs.take(MAX_SECTIONS).forEach { tab ->
            val container = inflater.inflate(R.layout.item_tv_home_row, rowsBox, false)
            (container.layoutParams as ViewGroup.MarginLayoutParams).topMargin = gap
            container.findViewById<TextView>(R.id.row_title).text = tab.name
            val grid = container.findViewById<HorizontalGridView>(R.id.row_grid)
            val adapter = TvPosterAdapter(
                R.layout.item_tv_home_row_card,
                ratingPrefix = getString(R.string.tv_home_rating_prefix)
            ) { card ->
                (card.payload as? DoubanItem)?.let { host.openSearch(it.title) }
            }
            grid.adapter = adapter
            // 首卡左侧留白：Leanback 贴边对齐会无视 padding，直接把第一张卡怼到屏幕左缘，
            // 所以用 windowAlignmentOffset 把对齐参考线右移一个 content padding 的距离。
            grid.setHasFixedSize(true)
            grid.itemAlignmentOffsetPercent = 0f
            grid.windowAlignment = HorizontalGridView.WINDOW_ALIGN_LOW_EDGE
            grid.windowAlignmentOffsetPercent =
                androidx.leanback.widget.BaseGridView.WINDOW_ALIGN_OFFSET_PERCENT_DISABLED
            grid.windowAlignmentOffset = resources.getDimensionPixelSize(R.dimen.tv_content_padding_start)
            grid.setRowHeight(rowHeight)
            grid.horizontalSpacing = spacing
            grid.clipChildren = false
            grid.clipToPadding = false
            TvFocus.enableCyclicHorizontal(grid)
            rowsBox.addView(container)
            sections += Section(tab, container, grid, adapter)
        }
    }

    // ==================== Hero ====================

    private fun bindHero(items: List<DoubanItem>, sectionName: String) {
        heroHandler.removeCallbacks(autoAdvance)
        heroContent.animate().cancel()
        heroContent.alpha = 1f
        heroItems = items.take(MAX_HERO_ITEMS)
        heroSectionName = sectionName
        heroIndex = 0
        heroItem = null
        if (heroItems.isEmpty()) {
            heroCard.visibility = View.GONE
            heroIndicators.removeAllViews()
            return
        }
        heroCard.visibility = View.VISIBLE
        renderHero(animateSwitch = false)
        scheduleAutoAdvance()
    }

    private fun showHero(index: Int) {
        if (heroItems.isEmpty()) return
        val next = (index + heroItems.size) % heroItems.size
        if (next == heroIndex && heroItem != null) {
            scheduleAutoAdvance()
            return
        }
        heroIndex = next
        renderHero(animateSwitch = heroItem != null)
        scheduleAutoAdvance()
    }

    private fun renderHero(animateSwitch: Boolean) {
        val item = heroItems.getOrNull(heroIndex) ?: return
        heroItem = item
        loadBackdrop(item.posterUrl, animateSwitch)

        heroTag.text = heroSectionName.ifBlank { getString(R.string.tv_douban_wall) }
        heroTitle.text = item.title

        // 豆瓣 subtitle 形如「2026 / 中国大陆 / 剧情 / 张晓波」：年份进胶囊，地区类型进元信息，剩下的当主演
        val parts = item.subtitle.split("/", "·").map { it.trim() }.filter { it.isNotEmpty() }
        val yearText = item.year.trim()
            .ifBlank { parts.firstOrNull { YEAR_REGEX.matches(it) } ?: "" }
        val rest = parts.filter { it != yearText }
        val region = rest.getOrNull(0).orEmpty()
        val genre = rest.getOrNull(1).orEmpty()
        val cast = rest.drop(2).joinToString(" / ")

        heroYear.text = yearText
        heroYear.visibility = if (yearText.isBlank()) View.GONE else View.VISIBLE

        val meta = listOf(yearText, region, genre).filter { it.isNotBlank() }.joinToString(" · ")
        heroMeta.visibility = if (meta.isBlank()) View.GONE else View.VISIBLE
        heroMeta.text = meta

        val rating = ratingText(item.rating)
        heroRating.visibility = if (rating.isBlank()) View.GONE else View.VISIBLE
        heroRating.text = getString(R.string.tv_home_rating_pill, rating)

        heroCast.visibility = if (cast.isBlank()) View.GONE else View.VISIBLE
        heroCast.text = getString(R.string.tv_home_cast, cast)

        heroCard.contentDescription = getString(
            R.string.tv_hero_carousel_content_description,
            heroIndex + 1,
            heroItems.size
        )
        updateHeroIndicators()
        if (animateSwitch) slideHeroText() else settleHeroText()
    }

    /** 背景图同时喂给清晰层和模糊层，切页时各自做一次交叉淡入。 */
    private fun loadBackdrop(url: String, animateSwitch: Boolean) {
        val fade = if (animateSwitch) HERO_CROSSFADE_MS else 0
        // 清晰层拿豆瓣原图（2000 宽）：服务端默认给的 270 宽缩略图铺满整屏会放大 14 倍
        bg.loadTvBackdrop(url, fade)
        // 模糊层反正要糊，用中号图省一半内存
        if (hasBlurLayer) {
            bgBlur.load(TvDoubanImage.medium(url)) { crossfade(fade) }
        }
    }

    private fun openCurrentHero() {
        heroItem?.title?.let { host.openSearch(it) }
    }

    /** 文案横向滑入 + 淡入（MarcoMovie 切页时就是这么一个小位移）。 */
    private fun slideHeroText() {
        val offset = HERO_TEXT_SLIDE_DP * resources.displayMetrics.density
        val decel = PathInterpolator(0.22f, 1f, 0.36f, 1f)
        listOf(heroTag, heroTitle, heroMeta, heroCast, heroYear, heroRating).forEach { view ->
            view.animate().cancel()
            view.translationX = offset
            view.alpha = 0.35f
            view.animate()
                .translationX(0f)
                .alpha(1f)
                .setDuration(HERO_TEXT_MS)
                .setInterpolator(decel)
                .start()
        }
    }

    private fun settleHeroText() {
        listOf(heroTag, heroTitle, heroMeta, heroCast, heroYear, heroRating).forEach { view ->
            view.animate().cancel()
            view.translationX = 0f
            view.alpha = 1f
        }
    }

    private fun updateHeroIndicators() {
        heroIndicators.removeAllViews()
        if (heroItems.size <= 1) return
        val dotSize = resources.getDimensionPixelSize(R.dimen.tv_hero_indicator_dot_size)
        val activeWidth = resources.getDimensionPixelSize(R.dimen.tv_hero_indicator_dot_active_width)
        val gap = resources.getDimensionPixelSize(R.dimen.tv_hero_indicator_gap)
        heroItems.forEachIndexed { index, _ ->
            val selected = index == heroIndex
            val dot = View(requireContext())
            dot.layoutParams = LinearLayout.LayoutParams(
                if (selected) activeWidth else dotSize,
                dotSize
            ).apply { marginEnd = if (index == heroItems.lastIndex) 0 else gap }
            dot.background = GradientDrawable().apply {
                shape = GradientDrawable.RECTANGLE
                cornerRadius = dotSize / 2f
                setColor(if (selected) 0xFFFFFFFF.toInt() else 0x66000000)
            }
            dot.isFocusable = false
            heroIndicators.addView(dot)
        }
    }

    private fun scheduleAutoAdvance() {
        heroHandler.removeCallbacks(autoAdvance)
        if (isAdded && heroItems.size > 1) {
            heroHandler.postDelayed(autoAdvance, HERO_INTERVAL_MS)
        }
    }

    // ==================== 上下移动 ====================

    /**
     * 上下键：Hero → 第 1 个分区 → … → 最后一个分区，列位置保持不变。
     * 返回 false 让默认逻辑接管（比如最上面一按 ↑ 回导航栏）。
     */
    private fun handleVertical(down: Boolean): Boolean {
        val focused = activity?.currentFocus ?: return false
        if (!isInside(focused, root)) return false

        if (isInside(focused, heroCard)) {
            if (!down) {
                // Hero 位于屏幕最顶端（top=0），而 dock 是覆盖在内容区之上的平级层，
                // 系统默认的 focusSearch(FOCUS_UP) 找不到「更上方」的焦点，会卡在 Hero。
                // 这里主动把焦点交回顶部 dock 的「发现」，形成 Hero ↑ → dock 的闭环。
                val home = navView?.findViewById<View>(R.id.rail_home)
                if (home != null) {
                    home.requestFocus()
                    return true
                }
                return false
            }
            return focusSection(0)
        }

        val index = sections.indexOfFirst { isInside(focused, it.container) }
        if (index < 0) return false
        val column = columnOf(focused, sections[index])

        if (down) {
            for (next in index + 1 until sections.size) {
                if (sections[next].adapter.itemCount > 0) return focusSection(next, column)
            }
            return false
        }
        if (index == 0) {
            heroCard.requestFocus()
            scroll.smoothScrollTo(0, 0)
            return true
        }
        for (prev in index - 1 downTo 0) {
            if (sections[prev].adapter.itemCount > 0) return focusSection(prev, column)
        }
        return false
    }

    private fun focusSection(index: Int, column: Int = 0): Boolean {
        val section = sections.getOrNull(index) ?: return false
        if (section.adapter.itemCount == 0) return false
        val position = column.coerceIn(0, section.adapter.itemCount - 1)
        section.grid.scrollToPosition(position)
        section.grid.post {
            focusGridItem(section, position)
            // 焦点落下去之后 ScrollView 会自己把卡片「完整露出」，把行标题顶出视口。
            // 这里再滚一次，把分区标题固定到导航栏下方。
            scroll.post { scrollSectionIntoView(index) }
        }
        return true
    }

    /** 目标卡片的 ViewHolder 可能要等一帧才建好，取不到就补几帧。 */
    private fun focusGridItem(section: Section, position: Int, attempt: Int = 0) {
        if (!isAdded) return
        val holder = section.grid.findViewHolderForAdapterPosition(position)
        if (holder != null) {
            holder.itemView.requestFocus()
        } else if (attempt < 5) {
            section.grid.post { focusGridItem(section, position, attempt + 1) }
        } else {
            section.grid.requestFocus()
        }
    }

    /** 把目标分区的标题滚到视口最上方（滚动后导航栏会自动隐藏，和参考图一致）。 */
    private fun scrollSectionIntoView(index: Int) {
        val section = sections.getOrNull(index) ?: return
        val top = section.container.top + rowsBox.top
        scroll.smoothScrollTo(0, (top - topInsetPx()).coerceAtLeast(0))
    }

    private fun topInsetPx(): Int =
        resources.getDimensionPixelSize(R.dimen.tv_home_row_title_offset)

    private fun columnOf(focused: View, section: Section): Int {
        val position = section.grid.getChildAdapterPosition(focused)
        return if (position >= 0) position else 0
    }

    private fun isInside(child: View?, parent: View): Boolean {
        var p: View? = child
        while (p != null) {
            if (p === parent) return true
            p = p.parent as? View
        }
        return false
    }

    // ==================== 杂项 ====================

    private fun filterItems(items: List<DoubanItem>): List<DoubanItem> =
        items.filterNot { HIDDEN_TITLES.any { hide -> it.title.contains(hide) } }

    private fun List<DoubanItem>.toPosters(): List<TvPoster> = map { item ->
        TvPoster(
            id = item.id,
            title = item.title,
            imageUrl = item.posterUrl,
            subtitle = listOfNotNull(
                item.year.takeIf { it.isNotBlank() },
                mediaTypeLabel(item.mediaType).takeIf { it.isNotBlank() }
            ).joinToString(" · "),
            rating = item.rating,
            badge = item.remarks
                .replace("更新至", "")
                .replace("全", "")
                .replace("共", "")
                .trim(),
            payload = item
        )
    }

    private fun mediaTypeLabel(type: String): String = when (type.lowercase()) {
        "tv" -> "剧集"
        "movie" -> "电影"
        "show" -> "综艺"
        "anime", "animation" -> "动漫"
        "documentary" -> "纪录片"
        else -> ""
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
        private val HIDDEN_TITLES = emptyList<String>()
        private val YEAR_REGEX = Regex("""^(19|20)\d{2}$""")
        private const val MAX_HERO_ITEMS = 6
        /** 首页最多显示几个横滑分区 */
        private const val MAX_SECTIONS = 6
        private const val HERO_INTERVAL_MS = 6500L
        private const val HERO_CROSSFADE_MS = 320
        private const val HERO_TEXT_MS = 140L
        private const val HERO_TEXT_SLIDE_DP = 10f
        private const val HERO_ACTION_FOCUS_SCALE = 1.06f
        /** 豆瓣接口有 IP 限流，分区之间留出间隔，避免 429 */
        private const val SECTION_LOAD_GAP_MS = 900L
        private const val SECTION_RETRY_GAP_MS = 1500L
    }
}
