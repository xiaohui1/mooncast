package com.mooncast.app.tv

import android.os.Bundle
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.leanback.widget.VerticalGridView
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.WatchHistoryItem
import com.mooncast.app.tv.adapter.TvContinueAdapter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** 观看历史：按最近播放排列，确认即通过 /history/resume 续播对应集数与进度。 */
class TvHistoryFragment : Fragment() {

    private val host: TvHost get() = requireActivity() as TvHost

    private lateinit var refreshButton: Button
    private lateinit var grid: VerticalGridView
    private lateinit var status: TextView

    private var hasLoaded = false
    private var reloadGeneration = 0
    private var resuming = false

    private val adapter = TvContinueAdapter { item ->
        onHistoryClicked(item)
    }

    override fun onCreateView(
        inflater: LayoutInflater,
        container: ViewGroup?,
        savedInstanceState: Bundle?
    ): View = inflater.inflate(R.layout.fragment_tv_history, container, false)

    override fun onViewCreated(view: View, savedInstanceState: Bundle?) {
        super.onViewCreated(view, savedInstanceState)
        refreshButton = view.findViewById(R.id.history_refresh)
        grid = view.findViewById(R.id.history_grid)
        status = view.findViewById(R.id.history_status)

        refreshButton.setOnClickListener { reload(force = true) }

        TvFocus.setupLeanbackGridFit(
            grid,
            itemWidthPx = resources.getDimensionPixelSize(R.dimen.tv_continue_width),
            spacingPx = resources.getDimensionPixelSize(R.dimen.tv_grid_gap),
            maxColumns = MAX_COLUMNS,
            clipOverflow = true
        )
        grid.adapter = adapter
    }

    fun reload(force: Boolean = false) {
        if (!isAdded) return
        if (!force && hasLoaded && adapter.itemCount > 0) return
        val generation = ++reloadGeneration
        if (adapter.itemCount == 0) {
            showStatus(getString(R.string.tv_history_loading))
        }
        viewLifecycleOwner.lifecycleScope.launch {
            runCatching { host.services.api.listHistory() }
                .onSuccess { list ->
                    if (!isAdded || generation != reloadGeneration) return@onSuccess
                    hasLoaded = true
                    adapter.submit(list)
                    if (list.isEmpty()) {
                        grid.visibility = View.GONE
                        showStatus(getString(R.string.tv_history_empty), retryable = false)
                    } else {
                        grid.visibility = View.VISIBLE
                        hideStatus()
                    }
                }
                .onFailure { err ->
                    if (err is CancellationException) throw err
                    if (!isAdded || generation != reloadGeneration) return@onFailure
                    if (adapter.itemCount == 0) {
                        grid.visibility = View.GONE
                        showStatus(err.message ?: getString(R.string.tv_retry), retryable = true)
                    } else {
                        requireContext().tvToast(err.message ?: getString(R.string.tv_retry))
                    }
                }
        }
    }

    private fun onHistoryClicked(item: WatchHistoryItem) {
        if (!isAdded) return
        if (resuming) {
            requireContext().tvToast(getString(R.string.tv_preparing))
            return
        }
        resuming = true
        requireContext().tvToast(getString(R.string.tv_preparing))
        viewLifecycleOwner.lifecycleScope.launch {
            try {
                resumeHistory(requireContext(), host.services.api, item)
            } catch (err: Throwable) {
                if (err is CancellationException) throw err
                if (isAdded) {
                    requireContext().tvToast(err.message ?: "继续播放失败")
                }
            } finally {
                resuming = false
            }
        }
    }

    private fun showStatus(msg: String, retryable: Boolean = false) {
        status.visibility = View.VISIBLE
        status.text = msg
        status.isFocusable = retryable
        status.isClickable = retryable
        if (retryable) {
            status.setOnClickListener { reload(force = true) }
        } else {
            status.setOnClickListener(null)
        }
    }

    private fun hideStatus() {
        status.visibility = View.GONE
        status.isFocusable = false
        status.isClickable = false
        status.setOnClickListener(null)
    }

    private companion object {
        const val MAX_COLUMNS = 4
    }
}
