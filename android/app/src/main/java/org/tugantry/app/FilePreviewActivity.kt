package org.tugantry.app

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.graphics.pdf.PdfRenderer
import android.os.Build
import android.os.Bundle
import android.os.ParcelFileDescriptor
import android.view.Gravity
import android.view.View
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.FileProvider
import androidx.core.graphics.createBitmap
import androidx.core.view.WindowCompat
import java.io.ByteArrayInputStream
import java.io.File
import java.util.concurrent.Executors

class FilePreviewActivity : ComponentActivity() {
    private lateinit var document: DownloadedFile
    private lateinit var file: File
    private lateinit var content: LinearLayout
    private lateinit var privacy: TextView
    private var pdf: PdfRenderer? = null
    private var pdfPage = 0
    private var bitmap: Bitmap? = null
    private var html: WebView? = null
    private val saver = Executors.newSingleThreadExecutor()

    private val save = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val destination = result.data?.data
        if (result.resultCode != RESULT_OK || destination == null || !::file.isInitialized) return@registerForActivityResult
        if (destination.scheme != "content" || destination.authority == "$packageName.files") {
            toast(R.string.file_save_failed)
            return@registerForActivityResult
        }
        saver.submit {
            val success = runCatching {
                contentResolver.openOutputStream(destination, "wt")?.use { output ->
                    file.inputStream().use { input -> input.copyTo(output) }
                } ?: error("save_failed")
            }.isSuccess
            runOnUiThread {
                if (!isFinishing && !isDestroyed) toast(if (success) R.string.file_saved else R.string.file_save_failed)
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        document = DownloadedFile(
            intent.getStringExtra("directory").orEmpty(),
            intent.getStringExtra("name").orEmpty(),
            DownloadRules.mimeType(intent.getStringExtra("mime")),
        )
        val resolved = document.resolve(this)
        if (resolved == null) {
            finish()
            return
        }
        file = resolved
        WindowCompat.setDecorFitsSystemWindows(window, false)
        if (Build.VERSION.SDK_INT >= 33) setRecentsScreenshotEnabled(false)
        val root = FrameLayout(this).apply { setBackgroundColor(Color.WHITE) }
        val layout = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        layout.addView(LinearLayout(this).apply {
            gravity = Gravity.CENTER_VERTICAL
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.close)
                setOnClickListener { finish() }
            })
            addView(TextView(this@FilePreviewActivity).apply {
                text = document.name
                textSize = 16f
                maxLines = 2
            }, LinearLayout.LayoutParams(0, -2, 1f))
        })
        content = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        layout.addView(content, LinearLayout.LayoutParams(-1, 0, 1f))
        layout.addView(LinearLayout(this).apply {
            gravity = Gravity.CENTER
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.save_file)
                setOnClickListener { saveFile() }
            })
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.share_file)
                setOnClickListener { shareFile(false) }
            })
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.open_file)
                setOnClickListener { shareFile(true) }
            })
        })
        root.addView(layout, FrameLayout.LayoutParams(-1, -1))
        privacy = TextView(this).apply {
            setText(R.string.app_name)
            gravity = Gravity.CENTER
            textSize = 24f
            setBackgroundColor(Color.WHITE)
            visibility = View.GONE
        }
        root.addView(privacy, FrameLayout.LayoutParams(-1, -1))
        setContentView(root)
        WebViewInsets.install(root, resizeForKeyboard = false)
        WindowCompat.getInsetsController(window, root).isAppearanceLightStatusBars = true
        WindowCompat.getInsetsController(window, root).isAppearanceLightNavigationBars = true
        try {
            when {
                DownloadRules.isHtml(document.name, document.mime) && file.length() <= 8 * 1024 * 1024 -> showHtml()
                document.mime == "application/pdf" || document.name.endsWith(".pdf", true) -> showPdf()
                document.mime.startsWith("image/") -> showImage()
                document.mime.startsWith("text/") && file.length() <= 2 * 1024 * 1024 -> showText()
                else -> showUnavailable()
            }
        } catch (_: Exception) {
            showUnavailable()
        }
    }

    private fun imageView(image: Bitmap) = ImageView(this).apply {
        setImageBitmap(image)
        adjustViewBounds = true
        scaleType = ImageView.ScaleType.FIT_CENTER
        contentDescription = document.name
    }

    private fun showImage() {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(file.path, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return showUnavailable()
        var sample = 1
        while (bounds.outWidth / sample > 2048 || bounds.outHeight / sample > 2048) sample *= 2
        val image = BitmapFactory.decodeFile(file.path, BitmapFactory.Options().apply { inSampleSize = sample })
            ?: return showUnavailable()
        bitmap = image
        content.addView(ScrollView(this).apply { addView(imageView(image)) })
    }

    private fun showPdf() {
        val descriptor = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
        try {
            pdf = PdfRenderer(descriptor)
        } catch (error: Exception) {
            descriptor.close()
            throw error
        }
        renderPdfPage()
    }

    private fun renderPdfPage() {
        val renderer = pdf ?: return
        content.removeAllViews()
        bitmap?.recycle()
        renderer.openPage(pdfPage).use { page ->
            val scale = minOf(2f, 2048f / maxOf(page.width, page.height))
            val image = createBitmap(maxOf(1, (page.width * scale).toInt()), maxOf(1, (page.height * scale).toInt()))
            image.eraseColor(Color.WHITE)
            page.render(image, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
            bitmap = image
            content.addView(imageView(image), LinearLayout.LayoutParams(-1, 0, 1f))
        }
        content.addView(LinearLayout(this).apply {
            gravity = Gravity.CENTER
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.previous_page)
                isEnabled = pdfPage > 0
                setOnClickListener { pdfPage--; renderPdfPage() }
            })
            addView(TextView(this@FilePreviewActivity).apply { text = getString(R.string.page_number, pdfPage + 1, renderer.pageCount) })
            addView(Button(this@FilePreviewActivity).apply {
                setText(R.string.next_page)
                isEnabled = pdfPage + 1 < renderer.pageCount
                setOnClickListener { pdfPage++; renderPdfPage() }
            })
        })
    }

    @SuppressLint("SetJavaScriptEnabled")
    private fun showHtml() {
        content.addView(TextView(this).apply { setText(R.string.static_preview) })
        val preview = WebView(this)
        preview.settings.apply {
            javaScriptEnabled = false
            domStorageEnabled = false
            allowContentAccess = false
            allowFileAccess = false
            blockNetworkLoads = true
        }
        preview.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest) =
                WebResourceResponse("text/plain", "UTF-8", ByteArrayInputStream(ByteArray(0)))
        }
        // An opaque data origin, no scripts, no network, and no native bridge or credentials.
        preview.loadDataWithBaseURL(null, file.readText(Charsets.UTF_8), "text/html", "UTF-8", null)
        html = preview
        content.addView(preview, LinearLayout.LayoutParams(-1, 0, 1f))
    }

    private fun showText() {
        content.addView(ScrollView(this).apply {
            addView(TextView(this@FilePreviewActivity).apply {
                text = file.readText(Charsets.UTF_8)
                setTextIsSelectable(true)
                setPadding(24, 16, 24, 16)
            })
        })
    }

    private fun showUnavailable() {
        content.removeAllViews()
        content.addView(TextView(this).apply {
            setText(R.string.preview_failed)
            gravity = Gravity.CENTER
            setPadding(24, 24, 24, 24)
        }, LinearLayout.LayoutParams(-1, -1))
    }

    private fun saveFile() {
        try {
            save.launch(Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
                addCategory(Intent.CATEGORY_OPENABLE)
                type = document.mime
                putExtra(Intent.EXTRA_TITLE, document.name)
            })
        } catch (_: ActivityNotFoundException) {
            toast(R.string.file_save_failed)
        }
    }

    private fun shareFile(open: Boolean) {
        val uri = FileProvider.getUriForFile(this, "$packageName.files", file)
        val action = Intent(if (open) Intent.ACTION_VIEW else Intent.ACTION_SEND).apply {
            if (open) setDataAndType(uri, document.mime) else {
                type = document.mime
                putExtra(Intent.EXTRA_STREAM, uri)
            }
            clipData = ClipData.newRawUri(document.name, uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        try {
            startActivity(Intent.createChooser(action, getString(if (open) R.string.open_file else R.string.share_file)))
        } catch (_: ActivityNotFoundException) {
            toast(R.string.preview_failed)
        }
    }

    override fun onResume() {
        super.onResume()
        if (::privacy.isInitialized) privacy.visibility = View.GONE
    }

    override fun onPause() {
        if (::privacy.isInitialized) {
            privacy.visibility = View.VISIBLE
            privacy.bringToFront()
        }
        super.onPause()
    }

    override fun onDestroy() {
        saver.shutdownNow()
        bitmap?.recycle()
        pdf?.close()
        html?.destroy()
        super.onDestroy()
    }

    private fun toast(message: Int) = Toast.makeText(this, message, Toast.LENGTH_LONG).show()
}
