package com.mooncast.app.tv

import android.os.Build
import java.util.concurrent.ConcurrentHashMap

/**
 * 片名检索用的拼音索引：把中文片名转成「全拼」与「首字母缩写」，
 * 这样遥控上敲 dxyjr 也能命中《多喜一家人》。
 *
 * 汉字转拼音依赖 android.icu（API 29+），旧机型上自动退化为「只匹配英文字面」，
 * 不会因为找不到 Transliterator 而崩溃。
 */
object PinyinIndex {

    /** 拼音转换引擎，防止旧机型加载不到 android.icu.text.Transliterator 时抛 NoClassDefFoundError。 */
    private interface Engine {
        fun toLatin(text: String): String
    }

    private val engine: Engine? by lazy {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) null else IcuEngine.create()
    }

    /** 单独成类，只有 API 29+ 才会被加载，避免老系统上解析到缺失的类。 */
    private object IcuEngine {
        fun create(): Engine? = runCatching {
            val t = android.icu.text.Transliterator.getInstance(
                "Han-Latin; NFD; [:Nonspacing Mark:] Remove; NFC"
            )
            object : Engine {
                override fun toLatin(text: String): String = t.transliterate(text) ?: text
            }
        }.getOrNull()
    }

    /** 片名 -> 小写音节列表。缓存音节本身，避免重复转换。 */
    private val cache = ConcurrentHashMap<String, List<String>>()

    private fun syllables(text: String): List<String> {
        cache[text]?.let { return it }
        val latin = runCatching { engine?.toLatin(text) }.getOrNull()
            ?: text.filter { it.code < 0x2E80 }
        // 罗马化结果形如 "duo xi yi jia ren"，按字母块切分成音节
        val parts = Regex("[a-zA-Z]+").findAll(latin).map { it.value.lowercase() }.toList()
        cache[text] = parts
        return parts
    }

    /** 全拼，如《多喜一家人》→ duoxiyijiaren */
    fun fullPinyin(text: String): String = syllables(text).joinToString("")

    /** 首字母缩写，如《多喜一家人》→ dxyjr */
    fun initials(text: String): String =
        syllables(text).joinToString("") { it.take(1) }

    /**
     * 判断片名是否匹配拼音查询。
     * 命中优先级：英文/中文原名 > 缩写完全相同 > 缩写前缀 > 缩写包含 > 全拼前缀 > 全拼包含。
     * 返回 0 表示不匹配。
     */
    fun matchScore(title: String, rawQuery: String): Int {
        val q = rawQuery.lowercase().filter { it.isLetterOrDigit() }
        if (q.isEmpty()) return 0
        // 纯英文片名直接按字面匹配
        val plain = title.lowercase().filter { it.isLetterOrDigit() }
        if (plain.startsWith(q)) return 100
        if (title.contains(rawQuery.trim())) return 96
        val ini = initials(title)
        if (ini.isEmpty()) return 0
        // 只敲一个字母时也要能出联想：首字母前缀即可，不等凑满两字母
        if (q.length == 1) {
            if (ini.startsWith(q)) return 80
            return if (fullPinyin(title).startsWith(q)) 55 else 0
        }
        if (ini == q) return 95
        if (ini.startsWith(q)) return 88
        if (ini.contains(q)) return 78
        val full = fullPinyin(title)
        if (full.startsWith(q)) return 62
        if (full.contains(q)) return 52
        return 0
    }

    fun isLatinQuery(raw: String): Boolean {
        val s = raw.trim()
        return s.isNotEmpty() && s.all { it.isLetter() && it.code < 0x2E80 }
    }
}
