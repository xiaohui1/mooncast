package com.mooncast.app.tv

import net.sourceforge.pinyin4j.PinyinHelper
import java.util.concurrent.ConcurrentHashMap

/**
 * 片名检索用的拼音索引：把中文片名转成「全拼」与「首字母缩写」，
 * 这样遥控上敲 dxyjr 也能命中《多喜一家人》。
 *
 * 以前依赖 android.icu（API 29+），Android 6/7/8/9 电视上直接退化成「只匹配英文」，
 * 表现就是首字母缩写永远搜不到。现在改用纯 Java 的 pinyin4j + 内置字典，
 * 全版本一致；多音字会同时保留多个读音组合（如 重 zhong/chong），避免漏检。
 */
object PinyinIndex {

    private const val MAX_VARIANTS = 16
    private const val MAX_READINGS_PER_CHAR = 4

    private data class Variants(val initials: Set<String>, val fulls: Set<String>)

    /** 片名 -> 拼音变体。缓存音节本身，避免重复转换。 */
    private val cache = ConcurrentHashMap<String, Variants>()

    private fun normalizeReading(raw: String): String {
        val cleaned = buildString {
            for (ch in raw.lowercase()) {
                when {
                    ch in 'a'..'z' -> append(ch)
                    ch == 'ü' -> append('v')
                    ch == ':' -> Unit // u: 已在前面转成 v，这里兜底忽略
                }
            }
        }
        // pinyin4j 默认输出 lu:4 / lv4 两种形式：去掉冒号后把 u: 处理成 v
        return cleaned.ifEmpty { "" }
    }

    private fun readingsOf(ch: Char): List<String> {
        val arr = runCatching { PinyinHelper.toHanyuPinyinStringArray(ch) }.getOrNull()
            ?: return emptyList()
        val out = LinkedHashSet<String>()
        for (raw in arr) {
            var reading = normalizeReading(raw)
            // lu: -> lv（pinyin4j 对 ü 有时输出 u:）
            if (raw.contains(':')) reading = reading.replace("u", "v")
            if (reading.isNotEmpty()) out.add(reading)
            if (out.size >= MAX_READINGS_PER_CHAR) break
        }
        return out.toList()
    }

    private fun variants(text: String): Variants {
        cache[text]?.let { return it }
        val tokens = ArrayList<List<String>>()
        var i = 0
        while (i < text.length) {
            val ch = text[i]
            if (ch.isLetterOrDigit() && ch.code < 0x2E80) {
                val start = i
                while (i < text.length && text[i].isLetterOrDigit() && text[i].code < 0x2E80) i++
                tokens.add(listOf(text.substring(start, i).lowercase()))
                continue
            }
            if (ch.code >= 0x2E80) {
                val rs = readingsOf(ch)
                if (rs.isNotEmpty()) tokens.add(rs)
            }
            i++
        }

        if (tokens.isEmpty()) {
            val empty = Variants(emptySet(), emptySet())
            cache[text] = empty
            return empty
        }

        // 全拼变体（多音字只保留前几种常见读音，组合上限 MAX_VARIANTS）
        var fulls = listOf("")
        for (opts in tokens) {
            val next = ArrayList<String>(MAX_VARIANTS)
            outer@ for (pre in fulls) {
                for (o in opts) {
                    next.add(pre + o)
                    if (next.size >= MAX_VARIANTS) break@outer
                }
            }
            fulls = next
        }

        // 首字母变体
        var initials = listOf("")
        for (opts in tokens) {
            val letters = opts.map { it.take(1) }.distinct()
            val next = ArrayList<String>(MAX_VARIANTS)
            outer@ for (pre in initials) {
                for (l in letters) {
                    next.add(pre + l)
                    if (next.size >= MAX_VARIANTS) break@outer
                }
            }
            initials = next
        }

        val result = Variants(initials.toSet(), fulls.toSet())
        cache[text] = result
        return result
    }

    /** 全拼，如《多喜一家人》→ duoxiyijiaren（多音字取第一个常见读音） */
    fun fullPinyin(text: String): String = variants(text).fulls.firstOrNull().orEmpty()

    /** 首字母缩写，如《多喜一家人》→ dxyjr */
    fun initials(text: String): String = variants(text).initials.firstOrNull().orEmpty()

    /**
     * 判断片名是否匹配拼音查询。
     * 命中优先级：英文/中文原名 > 缩写完全相同 > 缩写前缀 > 缩写包含 > 全拼前缀 > 全拼包含。
     * 返回 0 表示不匹配。
     */
    fun matchScore(title: String, rawQuery: String): Int {
        val q = normalizeQuery(rawQuery)
        if (q.isEmpty()) return 0
        // 纯英文片名直接按字面匹配
        val plain = title.lowercase().filter { it.isLetterOrDigit() }
        if (plain.startsWith(q)) return 100
        if (title.contains(rawQuery.trim())) return 96
        val v = variants(title)
        if (v.initials.isEmpty() && v.fulls.isEmpty()) return 0

        var best = 0
        for (ini in v.initials) {
            if (ini.isEmpty()) continue
            val score = when {
                ini == q -> 95
                q.length == 1 && ini.startsWith(q) -> 80
                ini.startsWith(q) -> 88
                ini.contains(q) -> 78
                else -> 0
            }
            if (score > best) best = score
        }
        for (full in v.fulls) {
            if (full.isEmpty()) continue
            val score = when {
                q.length == 1 && full.startsWith(q) -> 55
                full.startsWith(q) -> 62
                full.contains(q) -> 52
                else -> 0
            }
            if (score > best) best = score
        }
        return best
    }

    fun isLatinQuery(raw: String): Boolean {
        val s = raw.trim()
        return s.isNotEmpty() && s.all { it.isLetter() && it.code < 0x2E80 }
    }

    private fun normalizeQuery(raw: String): String {
        val sb = StringBuilder()
        for (ch in raw.trim().lowercase()) {
            when {
                ch in 'a'..'z' || ch in '0'..'9' -> sb.append(ch)
                ch == 'ü' -> sb.append('v')
                ch.code < 0x2E80 && ch.isLetterOrDigit() -> sb.append(ch)
            }
        }
        return sb.toString()
    }
}
