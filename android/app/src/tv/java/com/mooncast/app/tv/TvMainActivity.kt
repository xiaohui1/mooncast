package com.mooncast.app.tv

import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import android.widget.Button
import android.widget.TextView
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.fragment.app.Fragment
import androidx.lifecycle.lifecycleScope
import com.mooncast.app.R
import com.mooncast.app.api.EndpointResolveResult
import com.mooncast.app.ui.ServerFallbackDialog
import com.mooncast.app.update.AppUpdateManager
import com.mooncast.app.update.UpdateCheckResult
import com.mooncast.app.update.UpdateDialog
import kotlinx.coroutines.launch

/**
 * 电视主界面：顶栏 Tab（首页 / 私人影库 / 遥控搜片 / 设置）。
 *
 * 启动静默走 [com.mooncast.app.api.EndpointResolver]，全部线路失败才弹极简兜底框；
 * 未登录则进入双二维码配对页。首页与影库用 Fragment 切换，搜片/设置开独立 Activity。
 */
class TvMainActivity : AppCompatActivity(), TvHost {

    override lateinit var services: TvServices
        private set

    private lateinit var connecting: View
    private lateinit var connectingText: TextView
    private lateinit var content: View
    private lateinit var tabHome: Button
    private lateinit var tabLibrary: Button
    private lateinit var tabSearch: Button
    private lateinit var tabSettings: Button

    private lateinit var home: TvHomeFragment
    private lateinit var library: TvLibraryFragment

    private var tabsReady = false
    private var showingLibrary = false
    /** 本次启动自动订阅是否失败，用于配对页是否展开局域网推送。 */
    private var autoSubscribeFailed = false
    private var pairingInFlight = false

    private val updateManager by lazy { AppUpdateManager(this, services.prefs, services.api.httpClient) }
    private val updateDialog by lazy { UpdateDialog(this, services.prefs, updateManager, this) }

    private val pairingLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        pairingInFlight = false
        if (result.resultCode == RESULT_OK || services.hasSession()) {
            enterHome()
        } else {
            finish()
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_tv_main)
        services = TvServices(this)

        val root = findViewById<View>(R.id.tv_root)
        applyTvInsets(root)

        connecting = findViewById(R.id.tv_connecting)
        connectingText = findViewById(R.id.tv_connecting_text)
        content = findViewById(R.id.tv_content)
        tabHome = findViewById(R.id.tab_home)
        tabLibrary = findViewById(R.id.tab_library)
        tabSearch = findViewById(R.id.tab_search)
        tabSettings = findViewById(R.id.tab_settings)

        TvFocus.bindCyclicTabs(listOf(tabHome, tabLibrary, tabSearch, tabSettings)) { index ->
            when (index) {
                0 -> showHome()
                1 -> showLibrary()
                2 -> openSearch("")
                3 -> openSettings()
            }
        }

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                // 返回键弹层级：影库先回首页，首页再退出
                if (showingLibrary) {
                    showHome()
                    tabHome.requestFocus()
                } else {
                    finish()
                }
            }
        })

        val restoredHome = supportFragmentManager.findFragmentByTag(TAG_HOME) as? TvHomeFragment
        if (restoredHome != null) {
            home = restoredHome
            library = supportFragmentManager.findFragmentByTag(TAG_LIBRARY) as TvLibraryFragment
            tabsReady = true
            connecting.visibility = View.GONE
            content.visibility = View.VISIBLE
            return
        }
        home = TvHomeFragment()
        library = TvLibraryFragment()
        resolveAndEnter()
    }

    override fun onResume() {
        super.onResume()
        if (!tabsReady) return
        highlightTab(if (showingLibrary) 1 else 0)
        if (!services.hasSession() && !pairingInFlight) {
            launchPairing(showLanManual = autoSubscribeFailed)
        }
    }

    private fun resolveAndEnter() {
        connecting.visibility = View.VISIBLE
        connectingText.setText(R.string.tv_connecting)
        lifecycleScope.launch {
            val result = runCatching { services.resolver.resolveOnStartup() }
                .getOrElse { EndpointResolveResult.NeedsFallback(it.message ?: "连接失败") }
            when (result) {
                is EndpointResolveResult.Success -> {
                    autoSubscribeFailed = false
                    afterConnected()
                }
                is EndpointResolveResult.NeedsFallback -> {
                    autoSubscribeFailed = true
                    connecting.visibility = View.GONE
                    val dialog = ServerFallbackDialog(
                        this@TvMainActivity,
                        services.prefs,
                        services.resolver,
                        result.reason
                    ) { _ -> afterConnected() }
                    dialog.setOnCancelListener {
                        // 用户不想手填地址：改走局域网扫码推送
                        launchPairing(showLanManual = true)
                    }
                    dialog.show()
                }
            }
        }
    }

    private fun afterConnected() {
        silentOtaCheck()
        if (services.hasSession()) {
            enterHome()
        } else {
            launchPairing(showLanManual = autoSubscribeFailed)
        }
    }

    private fun silentOtaCheck() {
        lifecycleScope.launch {
            when (val r = updateManager.check(manual = false)) {
                is UpdateCheckResult.Available -> updateDialog.showAvailable(r.info)
                else -> Unit
            }
        }
    }

    private fun launchPairing(showLanManual: Boolean) {
        if (pairingInFlight) return
        pairingInFlight = true
        pairingLauncher.launch(
            TvPairingActivity.intent(this, showLanManual = showLanManual)
        )
    }

    private fun enterHome() {
        connecting.visibility = View.GONE
        content.visibility = View.VISIBLE
        if (tabsReady) {
            home.reload()
            library.reload(force = true)
            return
        }
        supportFragmentManager.beginTransaction()
            .add(R.id.tv_fragment_host, home, TAG_HOME)
            .add(R.id.tv_fragment_host, library, TAG_LIBRARY)
            .hide(library)
            .commitNowAllowingStateLoss()
        tabsReady = true
        showHome()
        tabHome.requestFocus()
    }

    private fun showHome() {
        if (!tabsReady) return
        showingLibrary = false
        switchFragment(home)
        highlightTab(0)
    }

    private fun showLibrary() {
        if (!tabsReady) return
        showingLibrary = true
        switchFragment(library)
        highlightTab(1)
        library.reload()
    }

    private fun switchFragment(target: Fragment) {
        val tx = supportFragmentManager.beginTransaction()
        listOf(home, library).forEach { f ->
            if (f.isAdded) {
                if (f === target) tx.show(f) else tx.hide(f)
            }
        }
        tx.commitNowAllowingStateLoss()
    }

    private fun highlightTab(index: Int) {
        val tabs = listOf(tabHome, tabLibrary, tabSearch, tabSettings)
        tabs.forEachIndexed { i, tab -> tab.isSelected = i == index }
    }

    override fun openSearch(keyword: String) {
        highlightTab(2)
        TvSearchActivity.start(this, keyword)
    }

    override fun openDetail(mediaId: Long) {
        TvDetailActivity.start(this, mediaId)
    }

    override fun openSettings() {
        highlightTab(3)
        TvSettingsActivity.start(this)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        // 菜单键直接进设置，符合电视遥控器习惯
        if (keyCode == KeyEvent.KEYCODE_MENU) {
            openSettings()
            return true
        }
        return super.onKeyDown(keyCode, event)
    }

    companion object {
        private const val TAG_HOME = "tv_home"
        private const val TAG_LIBRARY = "tv_library"
    }
}
