package com.mooncast.app.mobile.ui

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import androidx.swiperefreshlayout.widget.SwipeRefreshLayout
import com.google.android.material.chip.Chip
import com.google.android.material.chip.ChipGroup
import com.google.android.material.textfield.TextInputEditText
import com.mooncast.app.R
import com.mooncast.app.api.SearchItem
import com.mooncast.app.mobile.MobileHost
import com.mooncast.app.mobile.bindStatus
import com.mooncast.app.mobile.toast
import com.mooncast.app.mobile.ui.adapter.SearchResultAdapter
import kotlinx.coroutines.launch

/** 夸克 4K 搜片：历史胶囊 + 验活角标 + 点选即 preview/prepare。 */
class SearchFragment : Fragment() {

    private val host: MobileHost get() = requireActivity() as MobileHost

    private var searchInput: TextInputEditText? = null
    private lateinit var historyGroup: ChipGroup
    private lateinit var historyLabel: View
    private lateinit var results: RecyclerView
    private lateinit var swipeRefresh: SwipeRefreshLayout
    private lateinit var status: View

    private val adapter = SearchResultAdapter { play(it) }
    private var pendingQuery: String? = null
    private var lastQuery: String = ""

    override fun onCreateView(inflater: LayoutInflater, container: ViewGroup?, savedInstanceState: Bundle?): View {
        return inflater.inflate(R.layout.fragment_search, container, false)
    }

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        searchInput = view.findViewById(R.id.search_input)
        historyGroup = view.findViewById(R.id.history_chips)
        historyLabel = view.findViewById(R.id.history_label)
        results = view.findViewById(R.id.search_results)
        swipeRefresh = view.findViewById(R.id.search_refresh)
        status = view.findViewById(R.id.search_status)

        results.layoutManager = LinearLayoutManager(requireContext())
        results.adapter = adapter
        swipeRefresh.setColorSchemeResources(R.color.mobile_accent)
        swipeRefresh.setOnRefreshListener {
            val q = lastQuery.ifBlank { searchInput?.text?.toString().orEmpty() }
            if (q.isNotBlank()) runSearch(q, refresh = true) else swipeRefresh.isRefreshing = false
        }

        searchInput?.setOnEditorActionListener { _, action, _ ->
            if (action == EditorInfo.IME_ACTION_SEARCH) {
                submitQuery(searchInput?.text?.toString().orEmpty())
                true
            } else false
        }
        renderHistory()
        bindStatus(status, loading = false, message = getString(R.string.mobile_search_empty))
        pendingQuery?.let { submitQuery(it) }
    }

    override fun onResume() {
        super.onResume()
        if (view != null) renderHistory()
    }

    fun submitQuery(keyword: String) {
        val q = keyword.trim()
        if (q.isEmpty()) return
        pendingQuery = q
        val input = searchInput
        if (input == null) return
        input.setText(q)
        input.setSelection(q.length)
        host.services.prefs.addSearchHistory(q)
        renderHistory()
        runSearch(q, refresh = false)
    }

    private fun renderHistory() {
        if (!::historyGroup.isInitialized) return
        val history = host.services.prefs.getSearchHistory()
        historyGroup.removeAllViews()
        historyLabel.visibility = if (history.isEmpty()) View.GONE else View.VISIBLE
        val inflater = layoutInflater
        history.forEach { word ->
            val chip = inflater.inflate(R.layout.item_history_chip, historyGroup, false) as Chip
            chip.text = word
            chip.setOnClickListener { submitQuery(word) }
            historyGroup.addView(chip)
        }
    }

    private fun runSearch(keyword: String, refresh: Boolean) {
        lastQuery = keyword
        pendingQuery = null
        viewLifecycleOwner.lifecycleScope.launch {
            bindStatus(status, loading = true)
            runCatching { host.services.api.search(keyword, cursor = 0, limit = 20) }
                .onSuccess { list ->
                    adapter.submit(list)
                    bindStatus(
                        status,
                        loading = false,
                        message = if (list.isEmpty()) getString(R.string.mobile_no_results) else null
                    )
                }
                .onFailure { err ->
                    adapter.submit(emptyList())
                    bindStatus(status, loading = false, message = err.message ?: getString(R.string.mobile_retry)) {
                        runSearch(keyword, refresh)
                    }
                }
            swipeRefresh.isRefreshing = false
        }
    }

    private fun play(item: SearchItem) {
        adapter.setBusy(item.url)
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { playSearchItem(requireContext(), host.services.api, item) }
                .onFailure { requireContext().toast(it.message ?: "准备播放失败") }
            adapter.setBusy(null)
        }
    }
}
