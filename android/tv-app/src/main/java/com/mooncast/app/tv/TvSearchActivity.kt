package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.util.TypedValue
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.ImageView
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.leanback.widget.HorizontalGridView
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.ApiException
import com.mooncast.app.api.SearchItem
import com.mooncast.app.api.ShareFileItem
import com.mooncast.app.tv.adapter.SearchCard
import com.mooncast.app.tv.adapter.TvDirAdapter
import com.mooncast.app.tv.adapter.SourceChip
import com.mooncast.app.tv.adapter.TvSearchPosterAdapter
import com.mooncast.app.tv.adapter.TvSourceChipAdapter
import kotlinx.coroutines.Job
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.abs

/**
 * 遥控搜片：左侧内置键盘（拼音首字母 / 字母 / QWERTY / 123），
 * 右侧全源结果（大标题 + 计数胶囊 + 来源筛选 + 2:3 海报网格）。
 *
 * 键盘不弹系统输入法，直接敲拼音首字母，例如 dxyjr → 《多喜一家人》。
 */
class TvSearchActivity : AppCompatActivity() {

    override fun attachBaseContext(newBase: android.content.Context) {
        super.attachBaseContext(com.mooncast.app.tv.TvDisplayScale.wrap(newBase))
    }

    private val services by lazy { tvServices() }

    private lateinit var screen: View
    private lateinit var root: View
    private lateinit var content: ViewGroup
    private lateinit var leftPanel: View
    private lateinit var rightPanel: View
    private lateinit var field: View
    private lateinit var input: TextView
    private lateinit var keypadButton: View
    private lateinit var candidate: TextView
    private lateinit var segments: View
    private lateinit var tabs: List<TextView>
    private lateinit var phoneTab: TextView
    private lateinit var bar: View
    private lateinit var barTag: TextView
    private lateinit var barHint: TextView
    private lateinit var keyboard: TvSearchKeyboard
    private lateinit var resultTitle: TextView
    private lateinit var resultCount: TextView
    private lateinit var chips: HorizontalGridView
    private lateinit var statusLine: TextView
    private lateinit var completionRow: View
    private lateinit var completionChip: TextView
    private lateinit var results: VerticalGridView
    private lateinit var empty: TextView
    private lateinit var toast: TextView

    private lateinit var dirOverlay: View
    private lateinit var dirTitle: TextView
    private lateinit var dirStatus: TextView
    private lateinit var dirGrid: VerticalGridView
    private lateinit var dirActions: View
    private lateinit var dirRetry: Button
    private lateinit var dirPlay: Button
    private lateinit var dirCollect: Button
    private var dirJob: Job? = null
    private var collectingDir = false
    private var dirGridBaseHeight = 0

    private lateinit var qrOverlay: View
    private lateinit var qrImage: ImageView
    private lateinit var qrUrl: TextView
    private lateinit var qrStatus: TextView
    private lateinit var qrClose: Button
    private var inputServer: TvInputServer? = null
    @Volatile
    private var pageResumed = false

    private val dirAdapter = TvDirAdapter { file ->
        val item = dirItem ?: return@TvDirAdapter
        startFromDirectory(file, item)
    }

    private val chipAdapter = TvSourceChipAdapter { chip -> selectSource(chip.key.takeIf { it.isNotEmpty() }) }
    private val cardAdapter = TvSearchPosterAdapter { card ->
        val item = card.item
        if (item != null) showDirectory(item) else searchFor(card.title)
    }

    private var query = ""
    private var candidateTitle: String? = null
    private var allResults: List<SearchItem> = emptyList()
    private var selectedSource: String? = null
    private var hasSearched = false
    private var mode = TvSearchKeyboard.Mode.PINYIN

    private var baseMetrics: BaseMetrics? = null
    private var appliedPanelWidth = 0

    private var suggestJob: Job? = null
    private var toastJob: Job? = null

    /** 从首页/详情带入的片名：进入搜索页后立即按片名搜索，而不是停在空键盘。 */
    private var initialKeyword = ""
    /** 首次搜索完成后把焦点交给结果墙，方便遥控器直接选片。 */
    private var pendingAutoFocusResults = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_search)
        fadeInContent()
        applyTvInsets(findViewById(R.id.search_root))
        if (savedInstanceState == null) {
            initialKeyword = intent.getStringExtra(EXTRA_KEYWORD)?.trim().orEmpty()
        }

        screen = findViewById(R.id.search_screen)
        root = findViewById(R.id.search_root)
        content = findViewById(R.id.search_content)
        leftPanel = findViewById(R.id.search_left_panel)
        rightPanel = findViewById(R.id.search_right_panel)
        field = findViewById(R.id.search_field)
        input = findViewById(R.id.search_input)
        keypadButton = findViewById(R.id.search_keypad_button)
        candidate = findViewById(R.id.search_candidate)
        segments = findViewById(R.id.search_segments)
        bar = findViewById(R.id.search_bar)
        barTag = findViewById(R.id.search_bar_tag)
        barHint = findViewById(R.id.search_bar_hint)
        keyboard = findViewById(R.id.search_keyboard)
        resultTitle = findViewById(R.id.search_result_title)
        resultCount = findViewById(R.id.search_result_count)
        chips = findViewById(R.id.search_source_chips)
        statusLine = findViewById(R.id.search_status_line)
        completionRow = findViewById(R.id.search_completion_row)
        completionChip = findViewById(R.id.search_completion_chip)
        results = findViewById(R.id.search_results)
        empty = findViewById(R.id.search_empty)
        toast = findViewById(R.id.search_toast)

        tabs = listOf(
            findViewById(R.id.search_tab_keyboard),
            findViewById(R.id.search_tab_pinyin),
            findViewById(R.id.search_tab_letter),
            findViewById(R.id.search_tab_number)
        )
        tabs.forEachIndexed { index, tab ->
            tab.setOnClickListener { switchMode(TAB_MODES[index]) }
        }
        phoneTab = findViewById(R.id.search_tab_phone)
        phoneTab.setOnClickListener { showQrInput() }
        selectTab(1)

        qrOverlay = findViewById(R.id.search_qr_overlay)
        qrImage = findViewById(R.id.search_qr_image)
        qrUrl = findViewById(R.id.search_qr_url)
        qrStatus = findViewById(R.id.search_qr_status)
        qrClose = findViewById(R.id.search_qr_close)
        qrClose.setOnClickListener { hideQrInput(stopServer = true, restoreFocus = true) }

        dirOverlay = findViewById(R.id.search_dir_overlay)
        dirTitle = findViewById(R.id.search_dir_title)
        dirStatus = findViewById(R.id.search_dir_status)
        dirGrid = findViewById(R.id.search_dir_grid)
        dirActions = findViewById(R.id.search_dir_actions)
        dirRetry = findViewById(R.id.search_dir_retry)
        dirPlay = findViewById(R.id.search_dir_play)
        dirCollect = findViewById(R.id.search_dir_collect)
        dirRetry.setOnClickListener { dirItem?.let(::showDirectory) }
        dirPlay.setOnClickListener { dirItem?.let { startFromDirectory(null, it) } }
        dirCollect.setOnClickListener { collectCurrentDirectory() }
        dirGridBaseHeight = dirGrid.layoutParams.height
        TvFocus.setupLeanbackGrid(dirGrid, 1)
        dirGrid.adapter = dirAdapter

        TvFocus.setupLeanbackRow(
            chips,
            resources.getDimensionPixelSize(R.dimen.tv_search_filter_chip_height)
        )
        chips.adapter = chipAdapter

        TvFocus.setupLeanbackGrid(results, RESULT_COLUMNS, clipOverflow = true)
        // 卡片高度由封面宽度推算（wrap_content），行高不是定值：
        // 用 hasFixedSize=true 时 Leanback 会拿第一行的高度当总高，算出来的可滚动范围偏小，
        // 结果就是按↓到第二行就滚不动了。这里关掉。
        results.setHasFixedSize(false)
        results.horizontalSpacing = resources.getDimensionPixelSize(R.dimen.tv_search_poster_gap)
        results.verticalSpacing = resources.getDimensionPixelSize(R.dimen.tv_search_poster_gap)
        results.adapter = cardAdapter

        bindKeyboard()
        field.setOnClickListener { submit() }
        input.setOnClickListener { submit() }
        keypadButton.setOnClickListener { cycleMode() }
        candidate.setOnClickListener { candidateTitle?.let(::searchFor) }
        bar.setOnClickListener { submit() }

        barTag.visibility = View.GONE
        barHint.setText(R.string.tv_search_bar_idle)

        captureBaseMetrics()
        content.addOnLayoutChangeListener { _, l, t, r, b, ol, ot, or, ob ->
            if (b - t != ob - ot || r - l != or - ol) {
                // 布局过程中不能直接改尺寸，会触发二次布局；放到下一帧
                content.post {
                    resizePanel(content.width, content.height)
                    constrainResultsWidth()
                }
            }
        }

        // 片名池在后台预热（豆瓣榜单多页 + 影库 + 历史），敲字母就能直接联想
        TvTitleIndex.onChanged = {
            runOnUiThread {
                if (query.isNotBlank()) scheduleSuggest() else refreshHot()
            }
        }
        TvTitleIndex.warm(this, services)
        refreshHot()

        content.post {
            resizePanel(content.width, content.height)
            // 容器定宽后再校准一次网格宽度，避免 Leanback 在 UNSPECIFIED 下按内容测量
            constrainResultsWidth()
            if (initialKeyword.isNotEmpty()) {
                // 首页海报/详情页带入片名：直接搜，命中结果后焦点落到结果墙
                pendingAutoFocusResults = true
                searchFor(initialKeyword)
            } else {
                keyboard.focusFirstKey()
            }
        }
    }

    override fun onResume() {
        super.onResume()
        pageResumed = true
    }

    override fun onPause() {
        pageResumed = false
        super.onPause()
    }

    override fun onStop() {
        super.onStop()
        // 离开搜索页（含退到后台）立刻失效二维码会话，后台不再接受手机推送
        inputServer?.onSessionExpired = null
        inputServer?.stop()
        inputServer = null
        if (::qrOverlay.isInitialized && qrOverlay.visibility == View.VISIBLE) {
            qrOverlay.visibility = View.GONE
            (qrOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
        }
    }

    // ---- 左卡片尺寸：宽高比照设计稿，内部尺寸随宽度等比放大 ----

    private class BaseMetrics(
        val designWidth: Int,
        val panelPadding: Int,
        val fieldHeight: Int,
        val candidateHeight: Int,
        val barHeight: Int,
        val segmentHeight: Int,
        val gap: Int,
        val fieldText: Float,
        val candidateText: Float,
        val barText: Float,
        val segmentText: Float,
        val fieldPadStart: Int,
        val fieldPadEnd: Int
    )

    private fun captureBaseMetrics() {
        if (baseMetrics != null) return
        baseMetrics = BaseMetrics(
            designWidth = resources.getDimensionPixelSize(R.dimen.tv_search_left_width),
            panelPadding = leftPanel.paddingStart,
            fieldHeight = field.layoutParams.height,
            candidateHeight = candidate.layoutParams.height,
            barHeight = bar.layoutParams.height,
            segmentHeight = segments.layoutParams.height,
            gap = (candidate.layoutParams as? ViewGroup.MarginLayoutParams)?.topMargin ?: 0,
            fieldText = input.textSize,
            candidateText = candidate.textSize,
            barText = barHint.textSize,
            segmentText = tabs.first().textSize,
            fieldPadStart = field.paddingStart,
            fieldPadEnd = field.paddingEnd
        )
    }

    private fun resizePanel(contentWidth: Int, contentHeight: Int) {
        val base = baseMetrics ?: return
        if (contentHeight <= 0 || contentWidth <= 0) return
        val byAspect = (contentHeight / PANEL_ASPECT).toInt()
        val min = (base.designWidth * 0.9f).toInt()
        val max = (contentWidth * 0.44f).toInt()
        val width = byAspect.coerceIn(min, max)
        if (abs(width - appliedPanelWidth) <= 2) return
        appliedPanelWidth = width
        applyPanelMetrics(width, base)
        results.post { constrainResultsWidth() }
    }

    /**
     * 把结果网格宽度钉死为父容器给的确定像素值。
     *
     * VerticalGridView 在 match_parent 下，如果首次测量时父容器给的 measureSpec 是
     * UNSPECIFIED（weight 容器在首帧尚未定宽时会这样），Leanback 会按「所有列内容宽度
     * 之和」去测量，得到远超屏幕的宽度（实测 18110px / 5 列×3578）。之后容器定了宽，
     * 网格也不会回头收缩，于是只有第 0 列落在可见区——看起来就是「一张铺满的巨图」。
     *
     * 冷启动命中该时序时必现、Activity 复用时不现，正是用户说的「有概率」。
     * 这里在容器定宽后把网格宽度显式设为确定值，杜绝按内容测量。
     */
    private fun constrainResultsWidth() {
        val parentW = rightPanel.width
        if (parentW <= 0) {
            rightPanel.post { constrainResultsWidth() }
            return
        }
        val lp = results.layoutParams
        if (lp.width != parentW) {
            lp.width = parentW
            results.layoutParams = lp
        }
    }

    private fun applyPanelMetrics(width: Int, base: BaseMetrics) {
        leftPanel.layoutParams = leftPanel.layoutParams.apply { this.width = width }
        val s = (width.toFloat() / base.designWidth).coerceIn(0.7f, 1.7f)
        val pad = (base.panelPadding * s).toInt()
        leftPanel.setPadding(pad, pad, pad, pad)

        setHeight(field, base.fieldHeight * s)
        setHeight(candidate, base.candidateHeight * s)
        setHeight(bar, base.barHeight * s)
        tabs.forEach { setHeight(it, base.segmentHeight * s) }
        setTopMargin(candidate, base.gap * s)
        setTopMargin(bar, base.gap * s)
        setTopMargin(segments, base.gap * s)

        input.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.fieldText * s)
        candidate.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.candidateText * s)
        barTag.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.barText * s)
        barHint.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.barText * s)
        tabs.forEach { it.setTextSize(TypedValue.COMPLEX_UNIT_PX, base.segmentText * s) }

        field.setPadding(
            (base.fieldPadStart * s).toInt(), 0,
            (base.fieldPadEnd * s).toInt(), 0
        )
        leftPanel.requestLayout()
    }

    private fun setHeight(view: View, px: Float) {
        val lp = view.layoutParams
        val target = px.toInt().coerceAtLeast(1)
        if (lp.height == target) return
        lp.height = target
        view.layoutParams = lp
    }

    private fun setTopMargin(view: View, px: Float) {
        val lp = view.layoutParams as? ViewGroup.MarginLayoutParams ?: return
        val target = px.toInt().coerceAtLeast(0)
        if (lp.topMargin == target) return
        lp.topMargin = target
        view.layoutParams = lp
    }

    // ---- 键盘 ----

    private fun bindKeyboard() {
        keyboard.onLetter = { ch ->
            val piece = when (mode) {
                TvSearchKeyboard.Mode.LETTER -> ch
                else -> ch.lowercase()
            }
            if (query.length < 40) {
                query += piece
                onQueryChanged()
            }
        }
        keyboard.onBackspace = {
            if (query.isNotEmpty()) {
                query = query.dropLast(1)
                onQueryChanged()
            }
        }
        keyboard.onClear = {
            query = ""
            onQueryChanged()
        }
        keyboard.onSubmit = { submit() }
    }

    private fun switchMode(next: TvSearchKeyboard.Mode) {
        if (mode == next) return
        mode = next
        keyboard.setMode(next)
        selectTab(TAB_MODES.indexOf(next).coerceAtLeast(0))
        updateFocusChain()
        keyboard.post { keyboard.focusFirstKey() }
    }

    private fun cycleMode() {
        val index = TAB_MODES.indexOf(mode).coerceAtLeast(0)
        switchMode(TAB_MODES[(index + 1) % TAB_MODES.size])
    }

    private fun selectTab(index: Int) {
        tabs.forEachIndexed { i, tab -> tab.isSelected = i == index }
        if (::phoneTab.isInitialized) phoneTab.isSelected = false
    }

    // ---- 手机扫码输入 ----

    private fun showQrInput() {
        if (::qrOverlay.isInitialized && qrOverlay.visibility == View.VISIBLE) return
        val existing = inputServer
        val server = if (existing != null && existing.isRunning) {
            existing
        } else {
            TvInputServer(applicationContext) { text ->
                val clean = text.trim()
                when {
                    clean.isEmpty() -> TvPushResult(false, "输入内容为空，请返回重新输入")
                    !pageResumed -> TvPushResult(false, "电视搜索页已离开，请回到电视重新打开二维码")
                    else -> {
                        runOnUiThread {
                            if (pageResumed && !isFinishing && !isDestroyed) {
                                hideQrInput(stopServer = false, restoreFocus = false)
                                pendingAutoFocusResults = true
                                searchFor(clean)
                                showToast(getString(R.string.tv_search_phone_received, clean))
                            }
                        }
                        TvPushResult(true, "已推送到电视：$clean")
                    }
                }
            }.also { inputServer = it }
        }
        server.onSessionExpired = {
            runOnUiThread {
                if (inputServer === server && !isFinishing && !isDestroyed) {
                    val wasVisible = ::qrOverlay.isInitialized && qrOverlay.visibility == View.VISIBLE
                    hideQrInput(stopServer = true, restoreFocus = wasVisible)
                    if (wasVisible) showToast(getString(R.string.tv_search_phone_expired))
                }
            }
        }

        qrStatus.text = getString(R.string.tv_search_phone_starting)
        qrUrl.text = ""
        qrImage.setImageDrawable(null)
        // 允许子控件（关闭按钮）获焦，否则遥控器无法选中「关闭」
        (qrOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
        qrOverlay.visibility = View.VISIBLE
        qrOverlay.requestFocus()
        qrClose.post { if (qrOverlay.visibility == View.VISIBLE) qrClose.requestFocus() }

        val url = server.start()
        if (url.isNullOrBlank()) {
            qrStatus.text = getString(R.string.tv_search_phone_error)
            return
        }
        qrUrl.text = url
        qrStatus.text = getString(R.string.tv_search_phone_waiting)
        qrImage.setImageBitmap(QrCodeGenerator.generateBitmap(url, 480))
    }

    private fun hideQrInput(stopServer: Boolean, restoreFocus: Boolean) {
        if (!::qrOverlay.isInitialized) return
        qrOverlay.visibility = View.GONE
        (qrOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
        if (stopServer) {
            inputServer?.onSessionExpired = null
            inputServer?.stop()
            inputServer = null
        }
        if (restoreFocus) {
            phoneTab.post { phoneTab.requestFocus() }
        }
    }

    // ---- 输入与联想 ----

    private fun onQueryChanged() {
        input.text = query
        val q = query.trim()
        barTag.visibility = if (q.isEmpty()) View.GONE else View.VISIBLE
        barTag.text = q
        if (q.isEmpty()) {
            candidate.visibility = View.GONE
            candidateTitle = null
            hasSearched = false
            barHint.text = getString(R.string.tv_search_bar_idle)
            hideToast()
            refreshHot()
        }
        scheduleSuggest()
    }

    private fun scheduleSuggest() {
        suggestJob?.cancel()
        suggestJob = lifecycleScope.launch {
            delay(120L)
            val q = query.trim()
            if (q.isEmpty() || hasSearched) return@launch
            var hits = TvTitleIndex.suggest(q, 1)
            if (hits.isEmpty() && !TvTitleIndex.isPrimed) {
                barHint.text = getString(R.string.tv_search_pool_loading)
                TvTitleIndex.warm(this@TvSearchActivity, services)
                TvTitleIndex.awaitPrime()
            }
            if (TvTitleIndex.isPrimed && !TvTitleIndex.isDeep && q.length >= 2 && hits.isEmpty()) {
                barHint.text = getString(R.string.tv_search_pool_expanding)
                TvTitleIndex.expandInBackground(this@TvSearchActivity, services)
                TvTitleIndex.awaitExpand()
            }
            if (query.trim() != q) return@launch
            hits = TvTitleIndex.suggest(q, 1)
            val hit = hits.firstOrNull()
            candidateTitle = hit
            if (hit != null && hit != q) {
                candidate.text = hit
                candidate.visibility = View.VISIBLE
                barHint.text = getString(R.string.tv_search_bar_match)
            } else {
                candidate.visibility = View.GONE
                barHint.text = getString(R.string.tv_search_bar_ready)
            }
            updateFocusChain()
        }
    }

    private fun submit() {
        val kw = query.trim()
        if (kw.isEmpty()) {
            barHint.text = getString(R.string.tv_search_bar_idle)
            keyboard.focusFirstKey()
            return
        }
        suggestJob?.cancel()
        searchFor(candidateTitle?.takeIf { PinyinIndex.isLatinQuery(kw) } ?: kw)
    }

    private fun searchFor(raw: String) {
        val kw = raw.trim()
        if (kw.isEmpty()) return
        suggestJob?.cancel()
        setQueryText(kw)
        hasSearched = true
        candidatesClear()
        doSearch(kw)
    }

    private fun setQueryText(value: String) {
        query = value
        input.text = value
        barTag.text = value
        barTag.visibility = View.VISIBLE
    }

    private fun candidatesClear() {
        candidateTitle = null
        candidate.visibility = View.GONE
        barHint.text = getString(R.string.tv_search_bar_ready)
    }

    /** 拼音解析 + 服务端搜索都可能耗时；只展示最后一次搜索的结果。 */
    private var generation = 0

    private fun doSearch(raw: String) {
        val kw = raw.trim()
        if (kw.isEmpty()) return
        val gen = ++generation
        allResults = emptyList()
        selectedSource = null
        cardAdapter.submit(emptyList())
        empty.visibility = View.GONE
        chips.visibility = View.GONE
        completionRow.visibility = View.GONE
        resultTitle.text = getString(R.string.tv_search_result_of, kw)
        resultCount.text = getString(R.string.tv_search_counting)
        statusLine.text = getString(R.string.tv_search_status_searching)
        hideToast()

        lifecycleScope.launch {
            var effective = kw
            if (PinyinIndex.isLatinQuery(kw)) {
                runCatching { resolvePinyin(kw) }.getOrNull()?.let { effective = it }
                if (gen != generation) return@launch
                if (effective != kw) {
                    resultTitle.text = getString(R.string.tv_search_result_of, effective)
                }
            }
            services.prefs.addSearchHistory(effective)
            val result = runCatching { services.api.search(effective) }
            if (gen != generation) return@launch
            result.onFailure { err ->
                statusLine.text = err.message ?: getString(R.string.tv_retry)
                resultCount.text = getString(R.string.tv_search_count_failed)
                empty.visibility = View.VISIBLE
                empty.text = getString(R.string.tv_retry)
            }
            val list = result.getOrNull() ?: emptyList()
            if (list.isEmpty()) {
                if (result.isSuccess) {
                    statusLine.text = getString(R.string.tv_search_status_empty, effective)
                    resultCount.text = getString(R.string.tv_search_count_none)
                    empty.visibility = View.VISIBLE
                    empty.text = getString(R.string.tv_no_result)
                }
                return@launch
            }
            allResults = list
            empty.visibility = View.GONE
            resultCount.text = getString(R.string.tv_search_count_done, list.size)
            statusLine.text = getString(
                R.string.tv_search_status_done,
                list.size,
                list.map { it.source }.filter { it.isNotBlank() }.distinct().size,
                list.count { it.verified }
            )
            completionChip.text = effective
            barHint.text = getString(R.string.tv_search_bar_done, list.size)
            completionRow.visibility = View.VISIBLE
            TvTitleIndex.remember(this@TvSearchActivity, list.map { it.title })
            buildSourceChips(list)
            applyFilter(null)
            showToast(getString(R.string.tv_search_toast_more, list.size))
        }
    }

    private suspend fun resolvePinyin(raw: String): String? {
        val q = raw.trim()
        if (q.length < 2) return null
        TvTitleIndex.awaitPrime()
        var hit = TvTitleIndex.suggest(q, 1).firstOrNull()
        if (hit == null && !TvTitleIndex.isDeep) {
            TvTitleIndex.expandInBackground(this, services)
            TvTitleIndex.awaitExpand()
            hit = TvTitleIndex.suggest(q, 1).firstOrNull()
        }
        return hit
    }

    private fun buildSourceChips(list: List<SearchItem>) {
        val grouped = list.groupBy { friendlySource(it.source).ifEmpty { getString(R.string.tv_search_source_unknown) } }
        val chipsList = buildList {
            add(SourceChip("", getString(R.string.tv_search_chip_all, list.size)))
            grouped.entries.sortedByDescending { it.value.size }.forEach { (source, items) ->
                add(SourceChip(source, "$source ${items.size}"))
            }
        }
        chipAdapter.submit(chipsList, null)
        chips.visibility = View.VISIBLE
        updateFocusChain()
    }

    private fun selectSource(key: String?) {
        selectedSource = key
        applyFilter(key)
    }

    private fun applyFilter(key: String?) {
        val filtered = if (key == null) allResults else allResults.filter {
            friendlySource(it.source).ifEmpty { getString(R.string.tv_search_source_unknown) } == key
        }
        cardAdapter.submit(filtered.map { it.toCard() })
        chipAdapter.submit(currentChips(), key)
        // 每次换结果/换来源都回到第一行，避免沿用了上一批结果的滚动偏移
        results.scrollToPosition(0)
        if (pendingAutoFocusResults) {
            pendingAutoFocusResults = false
            if (filtered.isNotEmpty()) {
                results.post { results.requestFocus() }
            }
        }
    }

    private fun currentChips(): List<SourceChip> {
        if (allResults.isEmpty()) return emptyList()
        val grouped = allResults.groupBy { friendlySource(it.source).ifEmpty { "片源" } }
        return buildList {
            add(SourceChip("", getString(R.string.tv_search_chip_all, allResults.size)))
            grouped.entries.sortedByDescending { it.value.size }.forEach { (source, items) ->
                add(SourceChip(source, "$source ${items.size}"))
            }
        }
    }

    private fun SearchItem.toCard(): SearchCard = SearchCard(
        id = "$url|$password|$title",
        title = title.ifBlank { datetime },
        meta = buildString {
            if (tags.isNotEmpty()) append(tags.joinToString(" · "))
            val site = friendlySource(source)
            if (site.isNotBlank()) {
                if (isNotEmpty()) append(" · ")
                append(site)
            }
            if (isBlank()) append(datetime)
        },
        poster = TvTitleIndex.posterFor(title),
        badge = badgeOf(source),
        item = this
    )

    private fun badgeOf(source: String): String = friendlySource(source).take(2)

    /**
     * 服务端给的是插件 id（plugin.haitunsou），直接铺在筛选胶囊上太生硬，
     * 这里转成中文站名；没收录的就去掉 plugin. 前缀原样展示。
     */
    private fun friendlySource(raw: String): String {
        // 服务端格式是 plugin:haitunsou（也有 plugin.haitunsou 的写法），统一取最后一段
        val id = raw.trim().lowercase().substringAfterLast(':').substringAfterLast('.')
        if (id.isEmpty()) return ""
        SOURCE_NAMES[id]?.let { return it }
        return id.replaceFirstChar { it.uppercaseChar() }
    }

    // ---- 热门推荐（未搜索时的初始态） ----

    private fun refreshHot() {
        if (hasSearched) return
        val hot = TvTitleIndex.hotItems()
        resultTitle.text = getString(R.string.tv_search_hot_title)
        resultCount.text = if (hot.isEmpty()) {
            getString(R.string.tv_search_pool_loading)
        } else {
            getString(R.string.tv_search_count_hot, hot.size)
        }
        statusLine.text = getString(R.string.tv_search_hot_line)
        if (hot.isEmpty()) {
            cardAdapter.submit(emptyList())
            empty.visibility = View.VISIBLE
            empty.text = getString(R.string.tv_search_pool_loading)
            return
        }
        empty.visibility = View.GONE
        cardAdapter.submit(
            hot.map {
                SearchCard(
                    id = "hot|${it.title}",
                    title = it.title,
                    meta = it.meta,
                    poster = it.poster.ifBlank { TvTitleIndex.posterFor(it.title).orEmpty() }
                )
            }
        )
    }

    // ---- 焦点 ----

    private fun isInside(view: View?, parent: View?): Boolean {
        if (view == null || parent == null) return false
        var cur: View? = view
        while (cur != null) {
            if (cur === parent) return true
            cur = cur.parent as? View
        }
        return false
    }

    private fun updateFocusChain() {
        val candidateVisible = candidate.visibility == View.VISIBLE
        val chipVisible = chips.visibility == View.VISIBLE
        val tab = tabs.getOrNull(1) ?: return
        val firstKey = keyboard.firstKeyId

        field.nextFocusDownId = if (candidateVisible) candidate.id else firstKey
        input.nextFocusDownId = if (candidateVisible) candidate.id else firstKey
        candidate.nextFocusUpId = field.id
        candidate.nextFocusDownId = firstKey
        tabs.forEach { it.nextFocusDownId = firstKey }
        tab.nextFocusUpId = if (candidateVisible) candidate.id else field.id
        if (::phoneTab.isInitialized) {
            phoneTab.nextFocusDownId = firstKey
            phoneTab.nextFocusUpId = if (candidateVisible) candidate.id else field.id
        }
        chips.nextFocusUpId = View.NO_ID
        chips.nextFocusDownId = results.id
        results.nextFocusUpId = if (chipVisible) chips.id else firstKey
    }

    private fun focusTab(): Boolean {
        val index = TAB_MODES.indexOf(mode).coerceAtLeast(0)
        val tab = tabs.getOrNull(index) ?: return false
        return tab.requestFocus()
    }

    private fun focusFirstResult(): Boolean {
        if (cardAdapter.itemCount <= 0) return false
        results.scrollToPosition(0)
        results.post { results.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
        return true
    }

    private fun focusRight(): Boolean {
        val target: View = if (chips.visibility == View.VISIBLE) chips else results
        if (chips.visibility == View.VISIBLE) {
            chips.scrollToPosition(0)
            chips.post { chips.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
            return true
        }
        return focusFirstResult()
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (qrOverlay.visibility == View.VISIBLE) {
            return super.dispatchKeyEvent(event)
        }
        if (dirOverlay.visibility == View.VISIBLE) {
            if (handleDirectoryKey(event)) return true
            return super.dispatchKeyEvent(event)
        }
        if (event.action == KeyEvent.ACTION_DOWN) {
            val cur = currentFocus
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_RIGHT -> {
                    if (cur != null && isInside(cur, leftPanel)) {
                        val inKeyboard = keyboard.rowIndexOf(cur) >= 0
                        val isTab = tabs.contains(cur) || cur === phoneTab
                        // 只有键盘最右列 / 最后一个分段才跨栏，否则交给默认右移
                        val atEdge = when {
                            isTab -> cur === phoneTab
                            inKeyboard -> (cur.x + cur.width / 2f) > keyboard.width * 0.78f
                            else -> true
                        }
                        if (atEdge && focusRight()) return true
                    }
                }
                KeyEvent.KEYCODE_DPAD_LEFT -> {
                    if (isInside(cur, chips) || isInside(cur, results)) {
                        keyboard.focusFirstKey()
                        return true
                    }
                }
                KeyEvent.KEYCODE_DPAD_UP -> {
                    // 焦点在结果网格里先按行跳：Leanback 在「焦点是程序设置」时会失步，
                    // 按↓只走一行就卡住、也不再滚动。
                    if (cur != null && isInside(cur, results) && stepResults(-1)) return true
                    if (moveUp(cur)) return true
                }
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (cur != null && isInside(cur, results) && stepResults(1)) return true
                    if (moveDown(cur)) return true
                }
            }
        }
        return super.dispatchKeyEvent(event)
    }

    private fun moveUp(cur: View?): Boolean {
        if (cur == null) return false
        val row = keyboard.rowIndexOf(cur)
        if (row == 0) return focusTab()
        if (cur === candidate) {
            field.requestFocus()
            return true
        }
        if (tabs.contains(cur) || cur === phoneTab) {
            if (candidate.visibility == View.VISIBLE) candidate.requestFocus() else field.requestFocus()
            return true
        }
        if (isInside(cur, results)) {
            val child = results.focusedChild
            val pos = if (child != null) results.getChildAdapterPosition(child) else -1
            if (pos >= 0 && pos < RESULT_COLUMNS) {
                if (chips.visibility == View.VISIBLE) {
                    chips.scrollToPosition(0)
                    chips.post { chips.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
                    return true
                }
                return focusTab()
            }
        }
        return false
    }

    private fun moveDown(cur: View?): Boolean {
        if (cur == null) return false
        if (cur === field || cur === input) {
            if (candidate.visibility == View.VISIBLE) {
                candidate.requestFocus()
            } else {
                keyboard.focusFirstKey()
            }
            return true
        }
        if (cur === candidate) {
            keyboard.focusFirstKey()
            return true
        }
        if (tabs.contains(cur) || cur === phoneTab) {
            keyboard.focusFirstKey()
            return true
        }
        if (keyboard.rowIndexOf(cur) == keyboard.lastRowIndex()) return false
        if (isInside(cur, chips)) return focusFirstResult()
        return false
    }

    /** 结果网格按行上下移动；到边界返回 false，交给上层逻辑（回筛选行 / 回键盘）。 */
    private fun stepResults(deltaRows: Int): Boolean =
        TvFocus.stepRow(results, RESULT_COLUMNS, deltaRows)

    private fun showKeyboardFocus() {
        keyboard.post { keyboard.focusFirstKey() }
    }

    // ---- 提示浮层 ----

    private fun showToast(text: String) {
        toastJob?.cancel()
        toast.text = text
        toast.visibility = View.VISIBLE
        toastJob = lifecycleScope.launch {
            delay(3600L)
            toast.visibility = View.GONE
        }
    }

    private fun hideToast() {
        toastJob?.cancel()
        toast.visibility = View.GONE
    }

    // ---- 目录浮层：先看目录，选文件再播 ----

    private var dirItem: SearchItem? = null
    private var dirFiles: List<ShareFileItem> = emptyList()

    private fun showDirectory(item: SearchItem) {
        dirJob?.cancel()
        dirItem = item
        dirFiles = emptyList()
        dirAdapter.submit(emptyList())
        dirTitle.text = item.title.ifBlank { "目录" }
        dirStatus.text = "正在读取目录…"
        dirStatus.visibility = View.VISIBLE
        dirGrid.visibility = View.GONE
        if (dirGridBaseHeight > 0) {
            dirGrid.layoutParams = dirGrid.layoutParams.apply { height = dirGridBaseHeight }
        }
        dirActions.visibility = View.GONE
        dirCollect.visibility = View.GONE
        dirCollect.isEnabled = true
        dirCollect.text = getString(R.string.tv_search_dir_collect)
        collectingDir = false
        (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_BLOCK_DESCENDANTS
        dirOverlay.visibility = View.VISIBLE
        dirOverlay.requestFocus()
        dirJob = lifecycleScope.launch {
            var lastError: Throwable? = null
            var videos: List<ShareFileItem> = emptyList()
            for (attempt in 1..3) {
                try {
                    videos = pickShareVideos(
                        services.api.inspectShare(item.url, item.password, timeoutSeconds = 60L)
                    )
                    if (videos.isNotEmpty()) break
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    lastError = e
                    val retryable = e !is ApiException ||
                        e.statusCode == 408 || e.statusCode == 429 || e.statusCode >= 500
                    if (!retryable) break
                }
                if (attempt < 3) delay(700L)
            }
            if (dirItem !== item || dirOverlay.visibility != View.VISIBLE) return@launch
            dirFiles = videos
            if (videos.isEmpty()) {
                val reason = lastError?.message?.takeIf { it.isNotBlank() }
                    ?: "分享中未找到可播放的视频文件"
                dirStatus.text = "目录读取失败：$reason\n可重试，或直接播放默认视频"
                dirRetry.visibility = View.VISIBLE
                dirCollect.visibility = View.GONE
                dirActions.visibility = View.VISIBLE
                (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
                dirRetry.requestFocus()
            } else {
                dirStatus.text = "共 ${videos.size} 个文件 · 方向键选择，确认播放"
                dirGrid.visibility = View.VISIBLE
                // 底部多了收藏/播放操作行：把网格等比让出高度，避免小屏上卡片底部被挤出屏幕
                val reserve = if (dirGridBaseHeight > 0) {
                    resources.getDimensionPixelSize(R.dimen.tv_primary_min_height) +
                        resources.getDimensionPixelSize(R.dimen.tv_small_gap)
                } else 0
                dirGrid.layoutParams = dirGrid.layoutParams.apply {
                    height = if (dirGridBaseHeight > 0) {
                        (dirGridBaseHeight - reserve).coerceAtLeast(120)
                    } else height
                }
                dirRetry.visibility = View.GONE
                dirCollect.visibility = View.VISIBLE
                dirActions.visibility = View.VISIBLE
                (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
                dirAdapter.submit(videos) {
                    if (dirItem === item && dirOverlay.visibility == View.VISIBLE) {
                        focusDirFile(0)
                    }
                }
            }
        }
    }

    private fun focusDirFile(position: Int) {
        val count = dirAdapter.itemCount
        if (count <= 0 || dirGrid.visibility != View.VISIBLE) return
        val target = position.coerceIn(0, count - 1)
        dirGrid.scrollToPosition(target)
        dirGrid.post {
            val holder = dirGrid.findViewHolderForAdapterPosition(target)
            if (holder != null) {
                holder.itemView.requestFocus()
            } else {
                dirGrid.requestFocus()
                dirGrid.post { focusDirFile(target) }
            }
        }
    }

    private fun dirPosition(): Int {
        val child = dirGrid.focusedChild ?: return -1
        return dirGrid.getChildAdapterPosition(child).takeIf { it >= 0 } ?: -1
    }

    private fun handleDirectoryKey(event: KeyEvent): Boolean {
        if (event.action != KeyEvent.ACTION_DOWN) return false
        val cur = currentFocus
        if (cur === dirCollect || cur === dirPlay || cur === dirRetry) {
            // 操作行里按上回目录最后一项；左右交给系统在按钮间移动
            if (event.keyCode == KeyEvent.KEYCODE_DPAD_UP && dirAdapter.itemCount > 0) {
                focusDirFile(dirAdapter.itemCount - 1)
                return true
            }
            return false
        }
        if (dirAdapter.itemCount > 0 && dirGrid.visibility == View.VISIBLE) {
            val pos = dirPosition()
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_UP -> {
                    if (pos < 0) {
                        focusDirFile(dirAdapter.itemCount - 1)
                    } else {
                        focusDirFile((pos - 1 + dirAdapter.itemCount) % dirAdapter.itemCount)
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (pos < 0) {
                        focusDirFile(0)
                    } else if (pos >= dirAdapter.itemCount - 1) {
                        // 最后一项再往下：进入收藏 / 直接播放操作行
                        val action = if (dirCollect.visibility == View.VISIBLE) dirCollect else dirPlay
                        action.requestFocus()
                    } else {
                        focusDirFile(pos + 1)
                    }
                    return true
                }
                KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER -> {
                    val target = if (pos >= 0) pos else 0
                    focusDirFile(target)
                    if (pos >= 0) {
                        dirAdapter.itemAt(target)?.let { file ->
                            dirItem?.let { startFromDirectory(file, it) }
                        }
                    }
                    return true
                }
            }
        }
        return false
    }

    private fun collectCurrentDirectory() {
        val item = dirItem ?: return
        if (collectingDir) return
        val videos = dirFiles.filter { it.isVideo }
        if (videos.isEmpty()) {
            showToast("目录内没有可收藏的视频")
            return
        }
        collectingDir = true
        dirCollect.isEnabled = false
        dirCollect.text = getString(R.string.tv_search_dir_collecting)
        dirStatus.text = "正在转存到夸克影库并刮削，请稍候…"
        lifecycleScope.launch {
            runCatching {
                services.api.collectShareDirect(
                    shareUrl = item.url,
                    sharePwd = item.password,
                    fileIds = videos.map { it.fid },
                    title = item.title,
                    // 不显式传 media_type：由服务端按文件名/集号推断（单集 S02E03 也能识别为剧集）
                    enableTracking = false,
                    timeoutSeconds = 120L
                )
            }.onSuccess { media ->
                if (dirItem !== item) return@onSuccess
                val name = media?.title?.ifBlank { item.title } ?: item.title
                dirCollect.text = getString(R.string.tv_search_dir_collected)
                dirStatus.text = "已收藏到影库：$name"
                showToast("已收藏到影库：$name")
            }.onFailure { err ->
                if (dirItem !== item) return@onFailure
                dirCollect.isEnabled = true
                dirCollect.text = getString(R.string.tv_search_dir_collect)
                dirStatus.text = "收藏失败：${err.message ?: "未知错误"}"
                showToast("收藏失败：${err.message ?: "未知错误"}")
            }
            if (dirItem === item) collectingDir = false
        }
    }

    private fun hideDirectory() {
        dirJob?.cancel()
        dirOverlay.visibility = View.GONE
        (dirOverlay as ViewGroup).descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
        dirItem = null
        dirFiles = emptyList()
        dirAdapter.submit(emptyList())
        results.post {
            if (cardAdapter.itemCount > 0) results.requestFocus() else showKeyboardFocus()
        }
    }

    private fun startFromDirectory(chosen: ShareFileItem?, item: SearchItem) {
        dirJob?.cancel()
        dirOverlay.visibility = View.GONE
        showToast(getString(R.string.tv_preparing))
        lifecycleScope.launch {
            runCatching {
                if (chosen != null && dirFiles.isNotEmpty()) {
                    playSearchFile(this@TvSearchActivity, services.api, item, chosen, dirFiles)
                } else {
                    playSearchItem(this@TvSearchActivity, services.api, item)
                }
            }.onFailure { err ->
                showToast("打开片源失败：${err.message}")
            }
        }
    }

    override fun onBackPressed() {
        if (qrOverlay.visibility == View.VISIBLE) {
            hideQrInput(stopServer = true, restoreFocus = true)
            return
        }
        if (dirOverlay.visibility == View.VISIBLE) {
            hideDirectory()
            return
        }
        super.onBackPressed()
    }

    override fun onDestroy() {
        inputServer?.onSessionExpired = null
        inputServer?.stop()
        inputServer = null
        TvTitleIndex.onChanged = null
        suggestJob?.cancel()
        dirJob?.cancel()
        toastJob?.cancel()
        super.onDestroy()
    }

    companion object {
        private const val EXTRA_KEYWORD = "keyword"
        private const val RESULT_COLUMNS = 5

        /** 卡片宽度 / 高度（含内边距）：设计稿 755 × 1130，卡片始终按屏幕高度立起来 */
        private const val PANEL_ASPECT = 1.36f

        /** 插件 id → 站名；只影响展示，不影响筛选用的原始值 */
        private val SOURCE_NAMES = mapOf(
            "haitunsou" to "海豚搜",
            "xiaokupan" to "小酷盘",
            "yingso" to "影搜",
            "wanou" to "玩偶哥哥",
            "meitizy" to "美剧资源",
            "ash" to "ASH",
            "488run" to "488盘",
            "feikuai" to "飞快盘",
            "btbtlb" to "BT之家"
        )

        private val TAB_MODES = listOf(
            TvSearchKeyboard.Mode.KEYBOARD,
            TvSearchKeyboard.Mode.PINYIN,
            TvSearchKeyboard.Mode.LETTER,
            TvSearchKeyboard.Mode.NUMBER
        )

        fun start(context: Context, keyword: String = "") {
            context.startActivity(
                Intent(context, TvSearchActivity::class.java).putExtra(EXTRA_KEYWORD, keyword)
            )
        }
    }
}
