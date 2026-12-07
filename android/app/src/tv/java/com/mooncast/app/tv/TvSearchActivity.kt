package com.mooncast.app.tv

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import android.widget.Button
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.leanback.widget.HorizontalGridView
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem
import com.mooncast.app.api.ShareFileItem
import com.mooncast.app.tv.adapter.TvChipAdapter
import com.mooncast.app.tv.adapter.TvDirAdapter
import com.mooncast.app.tv.adapter.TvSearchAdapter
import kotlinx.coroutines.launch

/**
 * 遥控搜片：内置遥控键盘 + 热门搜索 + 历史胶囊 + 结果列表，点击 preview/prepare 秒播。
 * 键盘不弹系统输入法，直接敲拼音首字母，例如 ljswr → 《两京十五日》。
 */
class TvSearchActivity : AppCompatActivity() {

    private val services by lazy { tvServices() }

    private lateinit var input: TextView
    private lateinit var submit: Button
    private lateinit var keyboard: TvSearchKeyboard
    private lateinit var hotLabel: View
    private lateinit var hotRow: HorizontalGridView
    private lateinit var historyLabel: View
    private lateinit var historyRow: HorizontalGridView
    private lateinit var results: VerticalGridView
    private lateinit var status: TextView
    private lateinit var dirOverlay: View
    private lateinit var dirTitle: TextView
    private lateinit var dirStatus: TextView
    private lateinit var dirGrid: VerticalGridView

    private val dirAdapter = TvDirAdapter { file ->
        val item = dirItem ?: return@TvDirAdapter
        startFromDirectory(file, item)
    }

    private val hotChipAdapter = TvChipAdapter { keyword -> searchFromChip(keyword) }
    private val chipAdapter = TvChipAdapter { keyword -> searchFromChip(keyword) }
    private val resultAdapter = TvSearchAdapter(
        onClick = { item -> play(item) },
        focusUpIdProvider = {
            when {
                historyRow.visibility == View.VISIBLE -> historyRow.id
                hotRow.visibility == View.VISIBLE -> hotRow.id
                else -> input.id
            }
        }
    )

    /** 首字母匹配用的片名池：热门 + 影库 + 历史 + 搜索历史 */
    private val titlePool = LinkedHashSet<String>()
    private var titlePoolLoaded = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_search)
        applyTvInsets(findViewById(R.id.search_root))

        input = findViewById(R.id.search_input)
        submit = findViewById(R.id.search_submit)
        keyboard = findViewById(R.id.search_keyboard)
        hotLabel = findViewById(R.id.search_hot_label)
        hotRow = findViewById(R.id.search_hot)
        historyLabel = findViewById(R.id.search_history_label)
        historyRow = findViewById(R.id.search_history)
        results = findViewById(R.id.search_results)
        status = findViewById(R.id.search_status)
        dirOverlay = findViewById(R.id.search_dir_overlay)
        dirTitle = findViewById(R.id.search_dir_title)
        dirStatus = findViewById(R.id.search_dir_status)
        dirGrid = findViewById(R.id.search_dir_grid)
        TvFocus.setupLeanbackGrid(dirGrid, 1)
        dirGrid.adapter = dirAdapter

        val chipRowHeight = (52 * resources.displayMetrics.density).toInt()
        TvFocus.setupLeanbackRow(hotRow, chipRowHeight)
        hotRow.adapter = hotChipAdapter
        TvFocus.setupLeanbackRow(historyRow, chipRowHeight)
        historyRow.adapter = chipAdapter

        TvFocus.setupLeanbackGrid(results, 1)
        results.adapter = resultAdapter
        // 没结果时结果区不可获焦，避免焦点跑到看不见的空列表上
        results.isFocusable = false

        bindKeyboard()
        submit.setOnClickListener { submitSearch() }
        // 输入框获焦后按确认即可重新呼出键盘改词（不做自动弹出，否则收起键盘后会被焦点抢回）
        input.setOnClickListener { openKeyboard() }

        hotLabel.visibility = View.GONE
        hotRow.visibility = View.GONE
        bindHistory()
        updateFocusChain()
        loadHotSearches()

        val initial = intent.getStringExtra(EXTRA_KEYWORD).orEmpty()
        if (initial.isNotBlank()) {
            setQuery(initial)
            submitSearch()
        } else {
            openKeyboard()
            keyboard.post { keyboard.focusFirstKey() }
        }
    }

    private fun bindKeyboard() {
        keyboard.onLetter = { ch ->
            // 键盘显示大写，实际词条统一小写，拼音首字母匹配与服务端搜索都按小写走
            val piece = ch.lowercase()
            if (query.length < 40) {
                setQuery(query + piece)
                if (keyboard.visibility != View.VISIBLE) openKeyboard()
            }
        }
        keyboard.onBackspace = { if (query.isNotEmpty()) setQuery(query.dropLast(1)) }
        keyboard.onClear = { setQuery("") }
        keyboard.onSubmit = { submitSearch() }
    }

    private var query = ""

    private fun setQuery(value: String) {
        query = value
        input.text = value
    }

    private fun openKeyboard() {
        if (keyboard.visibility == View.VISIBLE) return
        keyboard.visibility = View.VISIBLE
        hotLabel.visibility = View.GONE
        hotRow.visibility = View.GONE
        historyLabel.visibility = View.GONE
        historyRow.visibility = View.GONE
        results.visibility = View.GONE
        updateFocusChain()
        keyboard.post { keyboard.focusFirstKey() }
    }

    private fun closeKeyboard() {
        if (keyboard.visibility != View.VISIBLE) return
        keyboard.visibility = View.GONE
        results.visibility = View.VISIBLE
        restoreHot()
        bindHistory()
        updateFocusChain()
    }

    /** 键盘收起后把热门搜索行放回来（键盘展开时它是藏起来的） */
    private fun restoreHot() {
        val hasHot = hotChipAdapter.itemCount > 0
        hotLabel.visibility = if (hasHot) View.VISIBLE else View.GONE
        hotRow.visibility = if (hasHot) View.VISIBLE else View.GONE
    }

    private fun submitSearch() {
        val kw = query.trim()
        if (kw.isEmpty()) {
            openKeyboard()
            showStatus(getString(R.string.tv_search_hint))
            return
        }
        closeKeyboard()
        doSearch(kw)
    }

    private fun searchFromChip(keyword: String) {
        setQuery(keyword)
        submitSearch()
    }

    /** 目录浮层/键盘展开时，返回键先收起它们，不直接退出搜片页 */
    override fun onBackPressed() {
        if (dirOverlay.visibility == View.VISIBLE) {
            hideDirectory()
            return
        }
        if (keyboard.visibility == View.VISIBLE) {
            closeKeyboard()
            input.requestFocus()
            return
        }
        super.onBackPressed()
    }

    /** 搜片页层级少，上下键直接在这里定死，避免焦点在键盘/胶囊/列表里跑丢。 */
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        // 目录浮层打开时，上下键交给浮层列表自己处理
        if (dirOverlay.visibility == View.VISIBLE) return super.dispatchKeyEvent(event)
        if (event.action == KeyEvent.ACTION_DOWN) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_UP -> if (moveFocusUp()) return true
                KeyEvent.KEYCODE_DPAD_DOWN -> if (moveFocusDown()) return true
            }
        }
        return super.dispatchKeyEvent(event)
    }

    private fun isInside(view: View?, parent: View?): Boolean {
        if (view == null || parent == null) return false
        var cur: View? = view
        while (cur != null) {
            if (cur === parent) return true
            cur = cur.parent as? View
        }
        return false
    }

    private fun focusChip(grid: HorizontalGridView, index: Int = 0): Boolean {
        if (grid.visibility != View.VISIBLE) return false
        if ((grid.adapter?.itemCount ?: 0) <= index) return false
        grid.scrollToPosition(index)
        grid.post { grid.findViewHolderForAdapterPosition(index)?.itemView?.requestFocus() }
        return true
    }

    private fun focusFirstResult(): Boolean {
        if (resultAdapter.itemCount <= 0) return false
        // 直接还给结果列表（它会记住上次焦点位置），拿不到焦点再退回第一条
        if (results.requestFocus()) return true
        results.post { results.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
        return true
    }

    /** 当前焦点在结果列表里是第几条，取不到返回 -1 */
    private fun resultPosition(): Int {
        val child = results.focusedChild ?: return -1
        return results.getChildAdapterPosition(child)
    }

    private fun moveFocusUp(): Boolean {
        val cur = currentFocus ?: return false
        val keyRow = keyboard.rowIndexOf(cur)
        if (keyRow >= 0) {
            // 键盘第一行再往上回到搜索栏，其余行交给键盘内部
            return keyRow == 0 && (input.requestFocus() || submit.requestFocus())
        }
        return when {
            // 列表里还有上一条就继续往上翻，翻到第一条才跳回胶囊行
            isInside(cur, results) ->
                if (resultPosition() > 0) false
                else focusChip(historyRow) || focusChip(hotRow) || input.requestFocus()
            isInside(cur, historyRow) -> focusChip(hotRow) || input.requestFocus()
            isInside(cur, hotRow) -> input.requestFocus()
            else -> false
        }
    }

    private fun moveFocusDown(): Boolean {
        val cur = currentFocus ?: return false
        val keyRow = keyboard.rowIndexOf(cur)
        if (keyRow >= 0) return false // 键盘内部下移交给系统默认
        return when {
            isInside(cur, hotRow) -> focusChip(historyRow) || focusFirstResult()
            isInside(cur, historyRow) -> focusFirstResult()
            cur === input || cur === submit || isInside(cur, input) || isInside(cur, submit) ->
                if (keyboard.visibility == View.VISIBLE) {
                    keyboard.focusFirstKey()
                    true
                } else {
                    focusChip(hotRow) || focusChip(historyRow) || focusFirstResult()
                }
            else -> false
        }
    }

    /** 热门搜索：优先取豆瓣热门片名，取不到则退回影库片名 */
    private fun loadHotSearches() {
        lifecycleScope.launch {
            val titles = runCatching {
                services.api.doubanHome().items.map { it.title }
            }.getOrElse { emptyList() }
            val fallback = if (titles.isEmpty()) {
                runCatching { services.api.listLibrary("all", "").map { it.title } }
                    .getOrElse { emptyList() }
            } else emptyList()
            val hot = (titles + fallback).map { it.trim() }.filter { it.isNotEmpty() }.distinct().take(10)
            if (hot.isEmpty()) return@launch
            titlePool.addAll(hot)
            hotChipAdapter.submit(hot)
            if (keyboard.visibility != View.VISIBLE) {
                hotLabel.visibility = View.VISIBLE
                hotRow.visibility = View.VISIBLE
            }
            updateFocusChain()
        }
    }

    /** 首字母缩写（如 ljswr）先换算成真实片名再搜 */
    private suspend fun resolvePinyinQuery(raw: String): String? {
        if (!PinyinIndex.isLatinQuery(raw)) return null
        val q = raw.trim()
        if (q.length < 2) return null
        ensureTitlePool()
        return titlePool
            .map { it to PinyinIndex.matchScore(it, q) }
            .filter { it.second > 0 }
            .maxByOrNull { it.second }
            ?.first
    }

    private suspend fun ensureTitlePool() {
        if (titlePoolLoaded) return
        runCatching { services.api.listLibrary("all", "").map { it.title } }
            .getOrNull()?.let { titlePool.addAll(it) }
        runCatching { services.api.listHistory().map { it.title } }
            .getOrNull()?.let { titlePool.addAll(it) }
        titlePool.addAll(services.prefs.getSearchHistory())
        titlePoolLoaded = true
    }

    private fun bindHistory() {
        val history = services.prefs.getSearchHistory()
        val show = history.isNotEmpty() && keyboard.visibility != View.VISIBLE
        historyLabel.visibility = if (show) View.VISIBLE else View.GONE
        historyRow.visibility = if (show) View.VISIBLE else View.GONE
        if (show) chipAdapter.submit(history)
        updateFocusChain()
    }

    /** 按当前显示情况串好 输入框 → 热门 → 历史 → 结果 的遥控焦点 */
    private fun updateFocusChain() {
        val keyboardVisible = keyboard.visibility == View.VISIBLE
        val hotVisible = hotRow.visibility == View.VISIBLE
        val historyVisible = historyRow.visibility == View.VISIBLE
        val firstRow = when {
            hotVisible -> hotRow
            historyVisible -> historyRow
            else -> results
        }
        input.nextFocusDownId = when {
            keyboardVisible -> keyboard.firstKeyId
            else -> firstRow.id
        }
        submit.nextFocusDownId = when {
            keyboardVisible -> keyboard.firstKeyId
            else -> firstRow.id
        }
        if (hotVisible) {
            hotRow.nextFocusUpId = input.id
            hotRow.nextFocusDownId = if (historyVisible) historyRow.id else results.id
        }
        if (historyVisible) {
            historyRow.nextFocusUpId = if (hotVisible) hotRow.id else input.id
            historyRow.nextFocusDownId = results.id
        }
        results.nextFocusUpId = when {
            historyVisible -> historyRow.id
            hotVisible -> hotRow.id
            else -> input.id
        }
    }

    private fun doSearch(raw: String) {
        val kw = raw.trim()
        if (kw.isEmpty()) {
            showStatus(getString(R.string.tv_search_hint))
            return
        }
        resultAdapter.submit(emptyList())
        results.isFocusable = false
        showStatus("正在搜索「$kw」…")
        lifecycleScope.launch {
            val resolved = runCatching { resolvePinyinQuery(kw) }.getOrNull()
            val effective = resolved ?: kw
            if (resolved != null && resolved != kw) {
                showStatus("首字母匹配到《$resolved》，正在搜索…")
            }
            services.prefs.addSearchHistory(effective)
            bindHistory()
            runCatching { services.api.search(effective) }
                .onSuccess { list ->
                    resultAdapter.submit(list)
                    results.isFocusable = list.isNotEmpty()
                    if (list.isEmpty()) {
                        showStatus(getString(R.string.tv_no_result))
                    } else {
                        hideStatus()
                        results.post { results.requestFocus() }
                    }
                }
                .onFailure { err ->
                    showStatus(err.message ?: getString(R.string.tv_retry))
                    status.setOnClickListener { doSearch(kw) }
                }
        }
    }

    private fun play(item: SearchItem) {
        showDirectory(item)
    }

    // ---- 目录浮层：先看目录，选文件再播 ----

    private var dirItem: SearchItem? = null
    private var dirFiles: List<ShareFileItem> = emptyList()

    private fun showDirectory(item: SearchItem) {
        dirItem = item
        dirFiles = emptyList()
        dirAdapter.submit(emptyList())
        dirTitle.text = item.title.ifBlank { "目录" }
        dirStatus.text = "正在读取目录…"
        dirStatus.visibility = View.VISIBLE
        dirOverlay.visibility = View.VISIBLE
        lifecycleScope.launch {
            val videos = runCatching { services.api.inspectShare(item.url, item.password) }
                .getOrNull().let { pickShareVideos(it.orEmpty()) }
            if (dirItem !== item || dirOverlay.visibility != View.VISIBLE) return@launch
            dirFiles = videos
            if (videos.isEmpty()) {
                dirStatus.text = "没读到目录，按确认直接开始播放"
                dirStatus.visibility = View.VISIBLE
            } else {
                dirStatus.text = "共 ${videos.size} 个文件 · 选中即播"
                dirStatus.visibility = View.VISIBLE
                dirAdapter.submit(videos)
                dirGrid.post { dirGrid.findViewHolderForAdapterPosition(0)?.itemView?.requestFocus() }
            }
        }
    }

    private fun hideDirectory() {
        dirOverlay.visibility = View.GONE
        dirItem = null
        results.post { results.requestFocus() }
    }

    private fun startFromDirectory(chosen: ShareFileItem?, item: SearchItem) {
        dirOverlay.visibility = View.GONE
        showStatus(getString(R.string.tv_preparing))
        lifecycleScope.launch {
            runCatching {
                if (chosen != null && dirFiles.isNotEmpty()) {
                    playSearchFile(this@TvSearchActivity, services.api, item, chosen, dirFiles)
                } else {
                    playSearchItem(this@TvSearchActivity, services.api, item)
                }
            }.onSuccess { hideStatus() }
                .onFailure { err ->
                    showStatus("打开片源失败：${err.message}")
                    status.requestFocus()
                }
        }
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
        private const val EXTRA_KEYWORD = "keyword"

        fun start(context: Context, keyword: String = "") {
            context.startActivity(
                Intent(context, TvSearchActivity::class.java).putExtra(EXTRA_KEYWORD, keyword)
            )
        }
    }
}