package org.tugantry.app

import android.Manifest
import android.annotation.SuppressLint
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.Color
import android.graphics.Typeface
import android.net.Uri
import android.net.http.SslError
import android.os.Build
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.webkit.CookieManager
import android.webkit.PermissionRequest
import android.webkit.SslErrorHandler
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.core.net.toUri
import androidx.core.view.WindowCompat
import androidx.core.view.isVisible
import java.io.ByteArrayInputStream
import java.util.concurrent.Executors

class MainActivity : ComponentActivity() {
    companion object {
        private const val ACTION_SWITCH_SERVER = "org.tugantry.app.SWITCH_SERVER"
    }

    private lateinit var root: FrameLayout
    private lateinit var workspace: WebView
    private lateinit var progress: ProgressBar
    private lateinit var errorPanel: LinearLayout
    private lateinit var errorText: TextView
    private lateinit var setupPanel: ScrollView
    private lateinit var serverInput: EditText
    private lateinit var ssoInput: EditText
    private lateinit var setupError: TextView
    private lateinit var connectButton: Button
    private lateinit var cancelSetupButton: Button
    private lateinit var privacy: TextView
    private lateinit var configStore: ServerConfigStore
    private lateinit var downloads: FileDownloads
    private val probeExecutor = Executors.newSingleThreadExecutor()

    private var activeProfile: ServerProfile? = null
    private var probing = false
    private var filePanel: LinearLayout? = null
    private var fileBrowser: WebView? = null
    private var fileCallback: ValueCallback<Array<Uri>>? = null
    private var fileSource: WebView? = null
    private var filePage: String? = null
    private var fileEpoch = -1L
    private var permissionRequest: PermissionRequest? = null
    private var permissionPage: String? = null
    private var permissionEpoch = -1L
    private var navigationEpoch = 0L
    private var resumed = false
    private var failedPage = false
    private val popups = mutableSetOf<WebView>()

    private val chooseFiles = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val callback = fileCallback
        fileCallback = null
        val source = fileSource
        fileSource = null
        if (callback == null) return@registerForActivityResult
        val profile = activeProfile
        if (result.resultCode != RESULT_OK || fileEpoch != navigationEpoch || source?.url != filePage ||
            (source !== workspace && source !== fileBrowser) || !NavigationPolicy.isWorkspace(profile, source?.url)
        ) {
            callback.onReceiveValue(null)
            return@registerForActivityResult
        }
        val data = result.data
        if ((data?.clipData?.itemCount ?: 0) > 20) {
            toast(R.string.file_selection_limit)
            callback.onReceiveValue(null)
            return@registerForActivityResult
        }
        val uris = if (data?.clipData != null) {
            val clip = data.clipData!!
            (0 until clip.itemCount).map { clip.getItemAt(it).uri }
        } else listOfNotNull(data?.data)
        if (uris.size > 20) {
            toast(R.string.file_selection_limit)
            callback.onReceiveValue(null)
            return@registerForActivityResult
        }
        val safe = uris.isNotEmpty() && uris.all {
            it.scheme == "content" && it.authority != "$packageName.files" &&
                checkUriPermission(
                    it,
                    android.os.Process.myPid(),
                    android.os.Process.myUid(),
                    Intent.FLAG_GRANT_READ_URI_PERMISSION,
                ) == PackageManager.PERMISSION_GRANTED
        }
        callback.onReceiveValue(if (safe) uris.toTypedArray() else null)
        if (!safe) toast(R.string.file_selection_failed)
    }

    private val microphone = registerForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        val request = permissionRequest
        val stillCurrent = permissionEpoch == navigationEpoch && workspace.url == permissionPage
        permissionRequest = null
        val profile = activeProfile
        if (request != null) {
            if (granted && !isFinishing && !isDestroyed && stillCurrent &&
                NavigationPolicy.isWorkspace(profile, workspace.url) &&
                NavigationPolicy.isWorkspace(profile, request.origin.toString())
            ) request.grant(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE)) else request.deny()
        }
        if (!granted) toast(R.string.microphone_denied)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        WindowCompat.setDecorFitsSystemWindows(window, false)
        if (Build.VERSION.SDK_INT >= 33) setRecentsScreenshotEnabled(false)
        configStore = ServerConfigStore(applicationContext)
        activeProfile = configStore.load()
        downloads = FileDownloads(applicationContext)
        root = FrameLayout(this).apply { setBackgroundColor(Color.WHITE) }
        try {
            workspace = createWebView()
        } catch (_: RuntimeException) {
            setContentView(TextView(this).apply {
                setText(R.string.webview_update)
                gravity = Gravity.CENTER
                setPadding(32, 32, 32, 32)
            })
            return
        }
        root.addView(workspace, FrameLayout.LayoutParams(-1, -1))
        progress = ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal).apply {
            max = 100
            visibility = View.GONE
        }
        root.addView(progress, FrameLayout.LayoutParams(-1, dp(3), Gravity.TOP))

        errorPanel = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setPadding(dp(28), dp(24), dp(28), dp(24))
            setBackgroundColor(Color.WHITE)
            visibility = View.GONE
            errorText = TextView(this@MainActivity).apply {
                setText(R.string.load_error)
                textSize = 17f
                gravity = Gravity.CENTER
            }
            addView(errorText)
            addView(LinearLayout(this@MainActivity).apply {
                gravity = Gravity.CENTER
                setPadding(0, dp(16), 0, 0)
                addView(Button(this@MainActivity).apply {
                    setText(R.string.retry)
                    setOnClickListener {
                        closeFiles()
                        loadWorkspace()
                    }
                })
                addView(Button(this@MainActivity).apply {
                    setText(R.string.switch_server)
                    setOnClickListener { showSetup(activeProfile) }
                })
            })
        }
        root.addView(errorPanel, FrameLayout.LayoutParams(-1, -1))

        setupPanel = buildSetupPanel()
        root.addView(setupPanel, FrameLayout.LayoutParams(-1, -1))

        privacy = TextView(this).apply {
            setText(R.string.app_name)
            textSize = 24f
            gravity = Gravity.CENTER
            setTextColor(Color.rgb(8, 103, 64))
            setBackgroundColor(Color.WHITE)
            visibility = View.GONE
            importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
        }
        root.addView(privacy, FrameLayout.LayoutParams(-1, -1))

        setContentView(root)
        WebViewInsets.install(root, resizeForKeyboard = true)
        WindowCompat.getInsetsController(window, root).isAppearanceLightStatusBars = true
        WindowCompat.getInsetsController(window, root).isAppearanceLightNavigationBars = true
        installSwitchServerShortcut()

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                when {
                    setupPanel.isVisible -> {
                        if (activeProfile != null) hideSetup() else moveTaskToBack(true)
                    }
                    filePanel != null -> closeFiles()
                    NavigationPolicy.isWorkspace(activeProfile, workspace.url) -> {
                        // Close the navigation drawer first; never traverse the OIDC back stack.
                        workspace.evaluateJavascript(
                            "(() => { const drawer = document.querySelector('button.sidebar-backdrop'); if (drawer) { drawer.click(); return 'closed'; } return 'home'; })();"
                        ) { result ->
                            if (result == "\"home\"" && resumed) moveTaskToBack(true)
                        }
                    }
                    else -> moveTaskToBack(true)
                }
            }
        })

        // Do not serialize browser/form state into a Bundle.
        if (!handleEntryIntent(intent)) {
            if (activeProfile != null) {
                hideSetup()
                loadWorkspace()
            } else {
                showSetup(null)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleEntryIntent(intent)
    }

    private fun handleEntryIntent(intent: Intent?): Boolean {
        if (intent == null) return false
        val prefill = ServerUrls.parseConnectDeepLink(intent.dataString)
        if (prefill != null) {
            showSetup(ServerProfile(serverOrigin = prefill.serverOrigin, ssoOrigin = prefill.ssoOrigin))
            return true
        }
        if (intent.action == ACTION_SWITCH_SERVER) {
            showSetup(activeProfile)
            return true
        }
        return false
    }

    private fun buildSetupPanel(): ScrollView {
        val scroll = ScrollView(this).apply {
            setBackgroundColor(Color.WHITE)
            isFillViewport = true
            visibility = View.GONE
        }
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_VERTICAL
            setPadding(dp(24), dp(28), dp(24), dp(28))
        }
        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
        }
        card.addView(TextView(this).apply {
            setText(R.string.setup_eyebrow)
            textSize = 11f
            setTextColor(Color.rgb(8, 103, 64))
            setTypeface(null, Typeface.BOLD)
            letterSpacing = 0.08f
        })
        card.addView(TextView(this).apply {
            setText(R.string.setup_title)
            textSize = 26f
            setTextColor(Color.rgb(25, 39, 32))
            setTypeface(null, Typeface.BOLD)
            setPadding(0, dp(6), 0, dp(8))
        })
        card.addView(TextView(this).apply {
            setText(R.string.setup_subtitle)
            textSize = 14f
            setTextColor(Color.rgb(92, 108, 99))
            setPadding(0, 0, 0, dp(18))
        })
        card.addView(TextView(this).apply {
            setText(R.string.server_url_label)
            textSize = 13f
            setTypeface(null, Typeface.BOLD)
            setTextColor(Color.rgb(25, 39, 32))
        })
        serverInput = EditText(this).apply {
            setHint(R.string.server_url_hint)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            maxLines = 2
        }
        card.addView(serverInput)
        card.addView(TextView(this).apply {
            setText(R.string.sso_url_label)
            textSize = 13f
            setTypeface(null, Typeface.BOLD)
            setTextColor(Color.rgb(25, 39, 32))
            setPadding(0, dp(14), 0, 0)
        })
        ssoInput = EditText(this).apply {
            setHint(R.string.sso_url_hint)
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            maxLines = 2
        }
        card.addView(ssoInput)
        setupError = TextView(this).apply {
            textSize = 13f
            setTextColor(Color.rgb(182, 58, 43))
            setPadding(0, dp(10), 0, 0)
            visibility = View.GONE
        }
        card.addView(setupError)
        connectButton = Button(this).apply {
            setText(R.string.connect_button)
            setBackgroundColor(Color.rgb(8, 103, 64))
            setTextColor(Color.WHITE)
            setOnClickListener { startServerConnect(pinnedOverride = null) }
        }
        card.addView(connectButton, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(18) })
        cancelSetupButton = Button(this).apply {
            setText(R.string.cancel_setup)
            visibility = View.GONE
            setOnClickListener { hideSetup() }
        }
        card.addView(cancelSetupButton, LinearLayout.LayoutParams(-1, -2).apply { topMargin = dp(8) })
        box.addView(card, LinearLayout.LayoutParams(-1, -2))
        scroll.addView(box)
        return scroll
    }

    private fun showSetup(prefill: ServerProfile?) {
        closeFiles()
        errorPanel.visibility = View.GONE
        progress.visibility = View.GONE
        setupError.visibility = View.GONE
        val candidate = prefill ?: activeProfile
        serverInput.setText(candidate?.serverOrigin.orEmpty())
        ssoInput.setText(candidate?.ssoOrigin.orEmpty())
        cancelSetupButton.visibility = if (activeProfile != null) View.VISIBLE else View.GONE
        setupPanel.visibility = View.VISIBLE
        setupPanel.bringToFront()
        privacy.bringToFront()
    }

    private fun hideSetup() {
        setupPanel.visibility = View.GONE
        setupError.visibility = View.GONE
    }

    private fun startServerConnect(pinnedOverride: String?) {
        if (probing) return
        val origin = ServerUrls.normalizeHttpsOrigin(serverInput.text?.toString())
        if (origin == null) {
            setupError.setText(R.string.invalid_server_url)
            setupError.visibility = View.VISIBLE
            return
        }
        val rawSso = ssoInput.text?.toString()?.trim().orEmpty()
        val ssoOrigin = if (rawSso.isEmpty()) "" else {
            ServerUrls.normalizeHttpsOrigin(rawSso) ?: run {
                setupError.setText(R.string.invalid_sso_url)
                setupError.visibility = View.VISIBLE
                return
            }
        }
        val cleanSso = if (ssoOrigin == origin) "" else ssoOrigin
        val candidatePin = pinnedOverride ?: activeProfile?.takeIf { it.serverOrigin == origin }?.pinnedCertSha256.orEmpty()

        probing = true
        setupError.visibility = View.GONE
        connectButton.isEnabled = false
        connectButton.setText(R.string.connecting_button)

        probeExecutor.submit {
            val outcome = TlsPinning.probeServer(origin, candidatePin)
            runOnUiThread {
                probing = false
                connectButton.isEnabled = true
                connectButton.setText(R.string.connect_button)
                if (isFinishing || isDestroyed) return@runOnUiThread
                when (outcome) {
                    is ProbeOutcome.Ready -> {
                        if (cleanSso.isEmpty() && outcome.detectedSsoOrigin.isNotEmpty()) {
                            AlertDialog.Builder(this)
                                .setTitle(R.string.sso_detected_title)
                                .setMessage(getString(R.string.sso_detected_body, outcome.detectedSsoOrigin))
                                .setPositiveButton(R.string.allow_sso_host) { _, _ ->
                                    ssoInput.setText(outcome.detectedSsoOrigin)
                                    completeServerSelection(
                                        ServerProfile(
                                            serverOrigin = origin,
                                            ssoOrigin = outcome.detectedSsoOrigin,
                                            pinnedCertSha256 = candidatePin,
                                        ),
                                    )
                                }
                                .setNegativeButton(android.R.string.cancel, null)
                                .show()
                        } else {
                            completeServerSelection(
                                ServerProfile(
                                    serverOrigin = origin,
                                    ssoOrigin = cleanSso,
                                    pinnedCertSha256 = candidatePin,
                                ),
                            )
                        }
                    }
                    is ProbeOutcome.UntrustedCertificate -> {
                        val formatted = ServerUrls.formatFingerprint(outcome.sha256Hex)
                        AlertDialog.Builder(this)
                            .setTitle(R.string.untrusted_cert_title)
                            .setMessage(getString(R.string.untrusted_cert_body, origin, outcome.subject, formatted))
                            .setPositiveButton(R.string.trust_pinned_cert) { _, _ ->
                                startServerConnect(pinnedOverride = outcome.sha256Hex)
                            }
                            .setNegativeButton(android.R.string.cancel, null)
                            .show()
                    }
                    is ProbeOutcome.NetworkError -> {
                        setupError.setText(R.string.probe_failed)
                        setupError.visibility = View.VISIBLE
                    }
                }
            }
        }
    }

    private fun completeServerSelection(profile: ServerProfile) {
        val originChanged = activeProfile?.serverOrigin != profile.serverOrigin || activeProfile?.ssoOrigin != profile.ssoOrigin
        configStore.save(profile)
        activeProfile = profile
        hideSetup()
        if (originChanged) {
            CookieManager.getInstance().removeAllCookies(null)
            CookieManager.getInstance().flush()
            workspace.clearCache(true)
            workspace.clearHistory()
        }
        loadWorkspace()
    }

    private fun installSwitchServerShortcut() {
        val manager = getSystemService(ShortcutManager::class.java) ?: return
        val intent = Intent(this, MainActivity::class.java).setAction(ACTION_SWITCH_SERVER)
        val shortcut = ShortcutInfo.Builder(this, "switch_server")
            .setShortLabel(getString(R.string.switch_server))
            .setLongLabel(getString(R.string.switch_server))
            .setIntent(intent)
            .build()
        runCatching { manager.dynamicShortcuts = listOf(shortcut) }
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun createWebView(): WebView = WebView(this).apply {
        setBackgroundColor(Color.WHITE)
        settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            useWideViewPort = true
            allowFileAccess = false
            allowContentAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            safeBrowsingEnabled = true
            setSupportMultipleWindows(true)
            javaScriptCanOpenWindowsAutomatically = true
            userAgentString += " TuGantry-Android/${BuildConfig.VERSION_NAME}"
        }
        val cookies = CookieManager.getInstance()
        cookies.setAcceptCookie(true)
        cookies.setAcceptThirdPartyCookies(this, false)
        WebView.setWebContentsDebuggingEnabled(BuildConfig.DEBUG)
        webViewClient = workspaceClient()
        webChromeClient = chromeClient(this)
        setDownloadListener { url, _, _, _, _ -> prepareDownload(url) }
    }

    private fun workspaceClient() = object : WebViewClient() {
        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
            val url = request.url.toString()
            val profile = activeProfile
            if (!request.isForMainFrame) return !NavigationPolicy.allowsInApp(profile, url)
            if (NavigationPolicy.allowsDownload(profile, url) && request.method == "GET") {
                prepareDownload(url)
                return true
            }
            if (NavigationPolicy.allowsInApp(profile, url)) return false
            if (request.hasGesture()) openExternal(url) else toast(R.string.link_blocked)
            return true
        }

        override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
            val scheme = request.url.scheme
            if (scheme == "http" || scheme == "file" || scheme == "content") {
                return WebResourceResponse("text/plain", "UTF-8", ByteArrayInputStream(ByteArray(0)))
            }
            return null
        }

        override fun onPageStarted(view: WebView, url: String?, favicon: android.graphics.Bitmap?) {
            navigationEpoch++
            denyMicrophone()
            if (view === workspace) {
                failedPage = false
                errorPanel.visibility = View.GONE
                progress.visibility = View.VISIBLE
            }
            if (!NavigationPolicy.allowsInApp(activeProfile, url)) {
                view.stopLoading()
                if (view === workspace) showError()
            }
        }

        override fun onPageFinished(view: WebView, url: String?) {
            CookieManager.getInstance().flush()
            if (view === workspace) {
                progress.visibility = View.GONE
                if (!failedPage && NavigationPolicy.isWorkspace(activeProfile, url)) workspace.clearHistory()
            }
        }

        override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
            if (request.isForMainFrame) {
                if (view === workspace) showError() else toast(R.string.load_error)
            }
        }

        override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
            if (request.isForMainFrame && response.statusCode >= 400) {
                if (view === workspace) showError() else toast(R.string.load_error)
            }
        }

        @SuppressLint("WebViewClientOnReceivedSslError")
        override fun onReceivedSslError(view: WebView, handler: SslErrorHandler, error: SslError) {
            if (TlsPinning.shouldProceedPinnedWebViewError(activeProfile, error)) {
                handler.proceed()
                return
            }
            handler.cancel()
            if (view === workspace) showError() else toast(R.string.load_error)
        }
    }

    private fun chromeClient(source: WebView) = object : WebChromeClient() {
        override fun onProgressChanged(view: WebView, value: Int) {
            if (view === workspace) progress.progress = value
        }

        override fun onShowFileChooser(view: WebView, callback: ValueCallback<Array<Uri>>, params: FileChooserParams): Boolean {
            if (!NavigationPolicy.isWorkspace(activeProfile, view.url)) return false
            fileCallback?.onReceiveValue(null)
            fileCallback = callback
            fileSource = view
            filePage = view.url
            fileEpoch = navigationEpoch
            val types = params.acceptTypes.flatMap { it.split(',') }.map { it.trim() }
                .filter { Regex("[a-zA-Z0-9.+*-]+/[a-zA-Z0-9.+*-]+").matches(it) }.distinct().take(16)
            val intent = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
                addCategory(Intent.CATEGORY_OPENABLE)
                type = types.singleOrNull() ?: "*/*"
                if (types.size > 1) putExtra(Intent.EXTRA_MIME_TYPES, types.toTypedArray())
                putExtra(Intent.EXTRA_ALLOW_MULTIPLE, params.mode == FileChooserParams.MODE_OPEN_MULTIPLE)
            }
            try {
                chooseFiles.launch(intent)
            } catch (_: ActivityNotFoundException) {
                fileCallback = null
                fileSource = null
                callback.onReceiveValue(null)
                toast(R.string.file_selection_failed)
            }
            return true
        }

        override fun onPermissionRequest(request: PermissionRequest) {
            runOnUiThread {
                denyMicrophone()
                val profile = activeProfile
                if (source !== workspace || !resumed ||
                    !NavigationPolicy.isWorkspace(profile, workspace.url) ||
                    !NavigationPolicy.isWorkspace(profile, request.origin.toString()) ||
                    !request.resources.contentEquals(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE))
                ) {
                    request.deny()
                    return@runOnUiThread
                }
                if (ContextCompat.checkSelfPermission(this@MainActivity, Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                    request.grant(arrayOf(PermissionRequest.RESOURCE_AUDIO_CAPTURE))
                } else {
                    permissionRequest = request
                    permissionPage = workspace.url
                    permissionEpoch = navigationEpoch
                    microphone.launch(Manifest.permission.RECORD_AUDIO)
                }
            }
        }

        override fun onPermissionRequestCanceled(request: PermissionRequest) {
            if (permissionRequest === request) permissionRequest = null
        }

        override fun onCreateWindow(view: WebView, isDialog: Boolean, isUserGesture: Boolean, resultMsg: android.os.Message): Boolean {
            if (!NavigationPolicy.isWorkspace(activeProfile, view.url) || popups.size >= 2) return false
            val popup = WebView(this@MainActivity)
            popup.settings.allowFileAccess = false
            popup.settings.allowContentAccess = false
            popup.settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            popup.setDownloadListener { url, _, _, _, _ ->
                prepareDownload(url)
                popup.post { releasePopup(popup) }
            }
            popup.webViewClient = object : WebViewClient() {
                private var routed = false

                override fun shouldOverrideUrlLoading(child: WebView, request: WebResourceRequest): Boolean {
                    val url = request.url.toString()
                    if (url == "about:blank") return false
                    if (!routed) routePopup(url, isUserGesture)
                    routed = true
                    child.post { releasePopup(child) }
                    return true
                }

                override fun onPageStarted(child: WebView, url: String?, favicon: android.graphics.Bitmap?) {
                    if (url == null || url == "about:blank" || routed) return
                    routed = true
                    child.stopLoading()
                    routePopup(url, isUserGesture)
                    child.post { releasePopup(child) }
                }

                override fun onReceivedSslError(child: WebView, handler: SslErrorHandler, error: SslError) {
                    handler.cancel()
                    child.post { releasePopup(child) }
                }
            }
            popups.add(popup)
            (resultMsg.obj as WebView.WebViewTransport).webView = popup
            resultMsg.sendToTarget()
            popup.postDelayed({ releasePopup(popup) }, 60_000)
            return true
        }

        override fun onCloseWindow(window: WebView) = releasePopup(window)
    }

    private fun routePopup(url: String, userGesture: Boolean) {
        val profile = activeProfile
        when {
            NavigationPolicy.isFileBrowser(profile, url) -> openFiles(url)
            NavigationPolicy.allowsDownload(profile, url) -> prepareDownload(url)
            NavigationPolicy.allowsInApp(profile, url) -> workspace.loadUrl(url)
            userGesture -> openExternal(url)
            else -> toast(R.string.link_blocked)
        }
    }

    private fun openFiles(url: String) {
        closeFiles()
        val panel = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setBackgroundColor(Color.WHITE)
        }
        val toolbar = LinearLayout(this).apply {
            gravity = Gravity.CENTER_VERTICAL
            addView(Button(this@MainActivity).apply {
                setText(R.string.close)
                setOnClickListener { closeFiles() }
            })
            addView(TextView(this@MainActivity).apply { setText(R.string.file_browser) }, LinearLayout.LayoutParams(0, -2, 1f))
        }
        panel.addView(toolbar)
        val browser = createWebView()
        panel.addView(browser, LinearLayout.LayoutParams(-1, 0, 1f))
        fileBrowser = browser
        filePanel = panel
        root.addView(panel, FrameLayout.LayoutParams(-1, -1))
        privacy.bringToFront()
        browser.loadUrl(url)
    }

    private fun closeFiles() {
        fileBrowser?.stopLoading()
        filePanel?.let { root.removeView(it) }
        fileBrowser?.destroy()
        fileBrowser = null
        filePanel = null
    }

    private fun prepareDownload(url: String) {
        if (url.startsWith("blob:")) {
            toast(R.string.blob_not_supported)
            return
        }
        val profile = activeProfile
        if (!NavigationPolicy.allowsDownload(profile, url)) {
            toast(R.string.link_blocked)
            return
        }
        val started = downloads.start(profile, url, CookieManager.getInstance().getCookie(url), workspace.settings.userAgentString) { file, tooLarge ->
            runOnUiThread {
                if (isFinishing || isDestroyed) return@runOnUiThread
                if (file == null) toast(if (tooLarge) R.string.download_too_large else R.string.download_failed)
                else startActivity(Intent(this, FilePreviewActivity::class.java).apply {
                    putExtra("directory", file.directory)
                    putExtra("name", file.name)
                    putExtra("mime", file.mime)
                })
            }
        }
        toast(if (started) R.string.downloading else R.string.download_busy)
    }

    private fun openExternal(url: String) {
        if (NavigationPolicy.httpsUri(url) == null) {
            toast(R.string.link_blocked)
            return
        }
        try {
            startActivity(Intent(Intent.ACTION_VIEW, url.toUri()).addCategory(Intent.CATEGORY_BROWSABLE))
        } catch (_: ActivityNotFoundException) {
            toast(R.string.no_browser)
        }
    }

    private fun releasePopup(view: WebView) {
        if (popups.remove(view)) view.destroy()
    }

    private fun denyMicrophone() {
        permissionRequest?.deny()
        permissionRequest = null
    }

    private fun loadWorkspace() {
        val profile = activeProfile
        if (profile == null) {
            showSetup(null)
            return
        }
        if (EngineSupport.supports(workspace.settings.userAgentString)) {
            workspace.loadUrl(profile.startUrl)
        } else {
            showError(R.string.webview_update)
        }
    }

    private fun showError(message: Int = R.string.load_error) {
        failedPage = true
        errorText.setText(message)
        progress.visibility = View.GONE
        errorPanel.visibility = View.VISIBLE
    }

    override fun onResume() {
        super.onResume()
        resumed = true
        if (::workspace.isInitialized) workspace.onResume()
        fileBrowser?.onResume()
        if (::privacy.isInitialized) privacy.visibility = View.GONE
        if (::workspace.isInitialized && NavigationPolicy.isWorkspace(activeProfile, workspace.url)) {
            workspace.evaluateJavascript("window.dispatchEvent(new Event('focus'));", null)
        }
    }

    override fun onPause() {
        resumed = false
        if (::privacy.isInitialized) {
            privacy.visibility = View.VISIBLE
            privacy.bringToFront()
        }
        if (::workspace.isInitialized) {
            CookieManager.getInstance().flush()
            workspace.onPause()
        }
        fileBrowser?.onPause()
        super.onPause()
    }

    override fun onDestroy() {
        probeExecutor.shutdownNow()
        denyMicrophone()
        fileCallback?.onReceiveValue(null)
        fileCallback = null
        fileSource = null
        popups.toList().forEach(::releasePopup)
        closeFiles()
        downloads.close()
        if (::workspace.isInitialized) {
            root.removeView(workspace)
            workspace.destroy()
        }
        super.onDestroy()
    }

    private fun toast(message: Int) = Toast.makeText(this, message, Toast.LENGTH_LONG).show()
    private fun dp(value: Int) = (value * resources.displayMetrics.density).toInt()
}
