package com.mooncast.app.tv

import android.content.Context
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import java.io.File

/**
 * 首字母联想用的片名池。
 *
 * 池子来源：豆瓣全部榜单（12 个分类 × 多页）+ 个人影库 + 观看历史 + 搜索历史 + 搜到的片名。
 * 只靠首页 24 条热门是不够的——《多喜一家人》就在热播剧第 2 页，所以这里会主动翻页补全。
 *
 * 结果落盘缓存 12 小时，冷启动直接读文件，敲第一个字母就有候选。
 */
object TvTitleIndex {

    private const val FILE_NAME = "tv_title_pool.txt"
    private const val CACHE_VERSION = "v5"
    private const val FRESH_MS = 12 * 60 * 60 * 1000L
    /** 池子里至少这么多片名才算「够用」，否则即使缓存没过期也补一轮。 */
    private const val MIN_USABLE = 150

    /** 首屏先抓这四个榜，两页 48 条足够覆盖在播热剧/热播综艺。 */
    private val QUICK_TABS = listOf("tv_hot", "show_hot", "movie_hot", "tv_animation")
    /** 全部补全时再扫的榜单。 */
    private val DEEP_TABS = listOf(
        "tv_chinese_best_weekly", "tv_global_best_weekly", "movie_weekly_best",
        "tv_domestic", "tv_american", "tv_japanese", "tv_korean", "tv_documentary"
    )
    private const val QUICK_PAGES = 2
    private const val MAX_PARALLEL = 3
    /** 补全时从第 3 页接着翻，避免重复抓预热已经拿到的两页。 */
    private val DEEP_EXTRA_PAGES = 3..4

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val mutex = Mutex()
    private val titles = LinkedHashSet<String>()
    /** 片名 → 豆瓣封面地址；搜索结果是分享链接，本身不带封面，靠这里补。 */
    private val posters = LinkedHashMap<String, String>()
    /** 首页预热拿到的第一部剧集列表，搜索页初始状态直接当「热门推荐」展示。 */
    @Volatile private var hot: List<TvTitleItem> = emptyList()

    @Volatile private var restored = false
    @Volatile private var primed = false
    @Volatile private var deep = false
    @Volatile private var cachedAt = 0L
    /** 池子每变一次 +1，界面据此判断要不要重算联想。 */
    @Volatile var version: Int = 0
        private set

    /** 池子更新后的回调（主线程调用方自行切线程）。 */
    @Volatile var onChanged: (() -> Unit)? = null

    private var primeJob: Job? = null
    private var expandJob: Job? = null

    val isPrimed: Boolean get() = primed
    val isDeep: Boolean get() = deep
    val size: Int get() = synchronized(titles) { titles.size }

    /** 页面一打开就预热，后台线程跑，不阻塞输入。 */
    fun warm(context: Context, services: TvServices) {
        if (primed || primeJob?.isActive == true) return
        val app = context.applicationContext
        primeJob = scope.launch { prime(app, services) }
    }

    /** 缩写在快池里没命中时，补全全部榜单，跑完再匹配一次。 */
    fun expandInBackground(context: Context, services: TvServices) {
        if (deep || expandJob?.isActive == true) return
        val app = context.applicationContext
        expandJob = scope.launch {
            prime(app, services)
            expand(app, services)
        }
    }

    suspend fun awaitPrime() {
        primeJob?.join()
    }

    suspend fun awaitExpand() {
        expandJob?.join()
    }

    fun snapshot(): List<String> = synchronized(titles) { titles.toList() }

    /** 后台匹配，片名池几百条也不会卡输入。 */
    suspend fun suggest(query: String, limit: Int): List<String> = withContext(Dispatchers.Default) {
        val q = query.trim()
        if (q.isEmpty()) return@withContext emptyList()
        // 同一个片名可能有多种写法（《多喜一家人》《多喜一家人 (2026) 4K》），按去掉标点后的名字归并，留分最高、最短的那条
        val best = LinkedHashMap<String, Pair<String, Int>>()
        for ((title, score) in snapshot().map { it to PinyinIndex.matchScore(it, q) }) {
            if (score <= 0) continue
            val key = title.filter { it.isLetterOrDigit() }.lowercase()
            val cur = best[key]
            if (cur == null || score > cur.second || (score == cur.second && title.length < cur.first.length)) {
                best[key] = title to score
            }
        }
        best.values
            .sortedWith(compareByDescending<Pair<String, Int>> { it.second }.thenBy { it.first.length })
            .map { it.first }
            .take(limit)
    }

    /** 搜到过的片名顺手收进池子，下次敲缩写就能联想。 */
    fun remember(context: Context, list: Collection<String>) {
        if (list.isEmpty()) return
        val app = context.applicationContext
        val cleaned = list.mapNotNull { cleanTitle(it) }
        val added = synchronized(titles) { cleaned.count { titles.add(it) } }
        if (added == 0) return
        bump()
        scope.launch { runCatching { save(app, deep) } }
    }

    /** 搜索结果里带一堆 4K/杜比/更30集 之类的后缀，收进池子前砍掉，否则联想出来全是长串。 */
    private fun cleanTitle(raw: String): String? {
        var t = raw.trim().substringBefore("【").trim()
        t = Regex(
            "\\s*(更|全)\\s*\\d+\\s*集.*$|\\s+(4K|8K|1080P|720P|HDR|SDR|DV|DDP\\d*\\.?\\d*|杜比|国语|粤语|国配|中字|双语|高码率|蓝光|WEB-DL).*$",
            RegexOption.IGNORE_CASE
        ).replace(t, "")
        t = Regex("\\s*\\(\\d{4}\\)\\s*$").replace(t, "")
        t = Regex("^[^\\p{L}\\p{Nd}]+").replace(t, "")
        t = t.trim().trim('*', ' ', '-', '·')
        return t.takeIf { it.length in 2..24 }
    }

    // ---- 加载 ----

    private suspend fun prime(context: Context, services: TvServices) {
        if (primed) return
        mutex.withLock {
            if (primed) return
            restoreIfNeeded(context)
            val fresh = System.currentTimeMillis() - cachedAt < FRESH_MS
            if (fresh && size >= MIN_USABLE) {
                primed = true
                return
            }
            val fetched = fetchItems(services, QUICK_TABS, 1..QUICK_PAGES)
            mergeItems(fetched)
            mergeTitles(fetchPersonal(services))
            if (hot.isEmpty()) {
                hot = fetched.filter { it.posterUrl.isNotBlank() }.take(18).map {
                    TvTitleItem(it.title, it.posterUrl, it.remarks.ifBlank { it.year })
                }
            }
            primed = true
            save(context, deep)
        }
    }

    private suspend fun expand(context: Context, services: TvServices) {
        if (deep) return
        mutex.withLock {
            if (deep) return
            val allTabs = runCatching { services.api.doubanHome().tabs.map { it.id } }
                .getOrDefault(emptyList())
                .filter { it.isNotBlank() }
                .ifEmpty { QUICK_TABS + DEEP_TABS }
            // 12 个榜单 × 2 页 ≈ 500 条片名；并发压到 3，别把服务端限流触发出来
            val more = fetchItems(services, allTabs, DEEP_EXTRA_PAGES) +
                fetchItems(services, allTabs.filterNot { it in QUICK_TABS }, 1..2)
            mergeItems(more)
            deep = true
            save(context, true)
        }
    }

    private suspend fun fetchItems(
        services: TvServices,
        tabs: List<String>,
        pages: IntRange
    ): List<com.mooncast.app.api.DoubanItem> = coroutineScope {
        val gate = Semaphore(MAX_PARALLEL)
        tabs.flatMap { tab ->
            pages.map { page ->
                async {
                    gate.withPermit {
                        runCatching { services.api.doubanCategory(tab, page) }
                            .getOrDefault(emptyList())
                    }
                }
            }
        }.awaitAll().flatten()
    }

    private suspend fun fetchPersonal(services: TvServices): List<String> = coroutineScope {
        val library = async {
            runCatching { services.api.listLibrary("all", "").map { it.title } }.getOrDefault(emptyList())
        }
        val history = async {
            runCatching { services.api.listHistory().map { it.title } }.getOrDefault(emptyList())
        }
        // 搜索历史里可能存着没匹配上的拼音串（如 dxyjr），只收中文片名
        val local = runCatching { services.prefs.getSearchHistory() }.getOrDefault(emptyList())
            .filter { title -> title.any { it.code > 0x2E80 } }
        library.await() + history.await() + local
    }

    private fun mergeTitles(list: Collection<String>) {
        val added = synchronized(titles) {
            var n = 0
            for (raw in list) {
                val t = raw.trim()
                if (t.isNotEmpty() && titles.add(t)) n++
            }
            n
        }
        cachedAt = System.currentTimeMillis()
        if (added > 0) bump()
    }

    private fun mergeItems(items: Collection<com.mooncast.app.api.DoubanItem>) {
        if (items.isEmpty()) return
        val added = synchronized(titles) {
            var n = 0
            for (item in items) {
                val t = item.title.trim()
                if (t.isBlank()) continue
                if (titles.add(t)) n++
                val key = cleanTitle(t) ?: t
                if (key.length >= 2 && item.posterUrl.isNotBlank()) {
                    posters[key] = item.posterUrl
                }
            }
            n
        }
        cachedAt = System.currentTimeMillis()
        if (added > 0) bump()
    }

    /** 搜索结果是分享链接，没有封面；按片名回查豆瓣海报，取「包含匹配」里最长的那个。 */
    fun posterFor(raw: String): String? {
        val key = cleanTitle(raw) ?: raw.trim()
        if (key.isBlank()) return null
        synchronized(posters) {
            posters[key]?.let { return it }
            var bestKey: String? = null
            var bestUrl: String? = null
            for ((k, v) in posters) {
                if (k.length < 2) continue
                if (!key.contains(k) && !k.contains(key)) continue
                if (bestKey == null || k.length > bestKey.length) {
                    bestKey = k
                    bestUrl = v
                }
            }
            return bestUrl
        }
    }

    /** 搜索页初始状态的「热门推荐」：预热时顺手留下的豆瓣条目（带封面）。 */
    fun hotItems(): List<TvTitleItem> = hot

    private fun bump() {
        version++
        onChanged?.invoke()
    }

    // ---- 磁盘缓存 ----

    private fun cacheFile(context: Context) = File(context.filesDir, FILE_NAME)

    private fun restoreIfNeeded(context: Context) {
        if (restored) return
        restored = true
        val file = cacheFile(context)
        if (!file.exists()) return
        runCatching {
            val lines = file.readLines()
            if (lines.isEmpty()) return
            val header = lines.first().split(' ')
            if (header.firstOrNull() != CACHE_VERSION) return
            val at = header.getOrNull(1)?.toLongOrNull() ?: 0L
            val isDeep = header.getOrNull(2) == "1"
            val loaded = lines.drop(1).mapNotNull { line ->
                val title = cleanTitle(line.substringBefore('\t')) ?: return@mapNotNull null
                val poster = line.substringAfter('\t', "").trim()
                if (poster.isNotBlank()) synchronized(posters) { posters[title] = poster }
                title
            }
            synchronized(titles) { titles.addAll(loaded) }
            cachedAt = at
            deep = isDeep
            // 豆瓣限流时首页热榜可能拉不到，先拿缓存里带封面的前 18 条顶上，
            // 搜索页初始状态就不会只剩一句「正在准备片名库」。
            if (hot.isEmpty()) {
                hot = loaded.mapNotNull { title ->
                    val poster = synchronized(posters) { posters[title] }.orEmpty()
                    if (poster.isBlank()) null else TvTitleItem(title, poster)
                }.take(18)
            }
            if (loaded.isNotEmpty()) bump()
        }
    }

    private fun save(context: Context, isDeep: Boolean) {
        val order = snapshot()
        val covers = synchronized(posters) { posters.toMap() }
        runCatching {
            val dir = context.filesDir
            val tmp = File(dir, "$FILE_NAME.tmp")
            val text = buildString {
                append(CACHE_VERSION).append(' ')
                append(System.currentTimeMillis()).append(' ')
                append(if (isDeep) 1 else 0).append('\n')
                for (title in order) {
                    append(title).append('\t').append(covers[title].orEmpty()).append('\n')
                }
            }
            tmp.writeText(text)
            val target = cacheFile(context)
            if (target.exists()) target.delete()
            tmp.renameTo(target)
            cachedAt = System.currentTimeMillis()
        }
    }
}

/** 搜索页热门推荐卡片：[title] 片名，[poster] 豆瓣封面，[meta] 角标文案（更新至 N 集 / 年份）。 */
data class TvTitleItem(val title: String, val poster: String, val meta: String = "")
