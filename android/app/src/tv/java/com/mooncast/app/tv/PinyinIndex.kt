package com.mooncast.app.tv

import android.icu.text.Transliterator
import java.util.concurrent.ConcurrentHashMap

/**
 * 片名检索用的拼音索引：把中文片名转成「全拼」与「首字母缩写」，
 * 这样遥控上敲 ljswr 也能命中《两京十五日》。
 */
object PinyinIndex {

    private val transliterator: Transliterator? = runCatching {
        Transliterator.getInstance("Han-Latin; NFD; [:Nonspacing Mark:] Remove; NFC")
    }.getOrNull()

    private val cache = ConcurrentHashMap<String, Pair<String, String>>()

    /** 返回 全拼(小写无分隔) to 首字母缩写。 */
    private fun syllables(text: String): List<String> {
        val cached = cache[text]
        if (cached != null) return cached.toList()
        val latin = runCatching { transliterator?.transliterate(text) }.getOrNull() ?: text
        // 罗马化结果形如 "liang jing shi wu ri"，按字母块切分成音节
        val parts = Regex("[a-zA-Z]+").findAll(latin).map { it.value.lowercase() }.toList()
        // 汉字含数字/英文字母时罗马化会原样保留，这里按原串逐段对齐，简单起见直接整体处理
        cache[text] = parts.joinToString("") to parts.joinToString("") { it.take(1) }
        return parts
    }

    /** 全拼，如《两京十五日》→ liangjingshiwuri */
    fun fullPinyin(text: String): String = syllables(text).joinToString("")

    /** 首字母缩写，如《两京十五日》→ ljswr */
    fun initials(text: String): String =
        syllables(text).joinToString("") { it.take(1) }

    /**
     * 判断片名是否匹配拼音查询。
     * 命中优先级：缩写完全相同 > 缩写前缀 > 缩写包含 > 全拼前缀。
     * 返回 0 表示不匹配。
     */
    fun matchScore(title: String, rawQuery: String): Int {
        val q = rawQuery.lowercase().filter { it.isLetterOrDigit() }
        if (q.length < 2) return 0
        // 纯英文片名直接按字面匹配
        val plain = title.lowercase().filter { it.isLetterOrDigit() }
        if (plain.startsWith(q)) return 100
        val ini = initials(title)
        if (ini.isEmpty()) return 0
        if (ini == q) return 95
        if (ini.startsWith(q)) return 85
        if (ini.contains(q)) return 70
        val full = fullPinyin(title)
        if (full.startsWith(q)) return 60
        if (full.contains(q)) return 50
        return 0
    }

    fun isLatinQuery(raw: String): Boolean {
        val s = raw.trim()
        return s.isNotEmpty() && s.all { it.isLetter() && it.code < 0x2E80 }
    }
}