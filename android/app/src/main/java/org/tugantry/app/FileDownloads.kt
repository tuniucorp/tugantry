package org.tugantry.app

import android.content.Context
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URI
import java.util.UUID
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors
import java.util.concurrent.Future

internal data class DownloadedFile(val directory: String, val name: String, val mime: String) {
    fun resolve(context: Context): File? {
        if (!Regex("[a-f0-9-]{36}").matches(directory) || name != DownloadRules.safeName(name)) return null
        val folder = File(context.cacheDir, "downloads/$directory")
        val file = File(folder, name)
        return file.takeIf { it.isFile && it.canonicalFile.parentFile == folder.canonicalFile }
    }
}

internal class FileDownloads(private val context: Context) {
    private val executor: ExecutorService = Executors.newSingleThreadExecutor()
    private var pending: Future<*>? = null

    fun start(
        profile: ServerProfile?,
        url: String,
        cookie: String?,
        userAgent: String,
        complete: (DownloadedFile?, Boolean) -> Unit,
    ): Boolean {
        if (profile == null || pending?.isDone == false || !NavigationPolicy.allowsDownload(profile, url)) return false
        pending = executor.submit {
            var directory: File? = null
            var connection: HttpURLConnection? = null
            var result: DownloadedFile? = null
            var tooLarge = false
            try {
                prune()
                connection = (URI(url).toURL().openConnection() as HttpURLConnection).apply {
                    TlsPinning.applyPinIfConfigured(this, profile, url)
                    instanceFollowRedirects = false
                    connectTimeout = 15_000
                    readTimeout = 30_000
                    useCaches = false
                    setRequestProperty("User-Agent", userAgent)
                    setRequestProperty("Accept-Encoding", "identity")
                    if (!cookie.isNullOrBlank()) setRequestProperty("Cookie", cookie)
                }
                // No redirects, retries, credential export, or background download manager.
                if (connection.responseCode != HttpURLConnection.HTTP_OK) throw IOException("download_failed")
                val expected = connection.contentLengthLong
                if (expected > DownloadRules.MAX_BYTES) throw SizeLimitException()
                val uri = URI(url)
                val name = DownloadRules.fileName(connection.getHeaderField("Content-Disposition"), uri.path.substringAfterLast('/'))
                val mime = DownloadRules.mimeType(connection.contentType)
                val id = UUID.randomUUID().toString()
                directory = File(context.cacheDir, "downloads/$id")
                if (!directory.mkdirs()) throw IOException("download_failed")
                val output = File(directory, name)
                val started = System.nanoTime()
                connection.inputStream.use { input ->
                    output.outputStream().use { target ->
                        val buffer = ByteArray(32 * 1024)
                        var total = 0L
                        while (true) {
                            if (Thread.currentThread().isInterrupted || System.nanoTime() - started > 300_000_000_000L) {
                                throw IOException("download_cancelled")
                            }
                            val read = input.read(buffer)
                            if (read < 0) break
                            total += read
                            if (total > DownloadRules.MAX_BYTES) throw SizeLimitException()
                            target.write(buffer, 0, read)
                        }
                        if (expected >= 0 && total != expected) throw IOException("download_incomplete")
                    }
                }
                result = DownloadedFile(id, name, mime)
            } catch (_: SizeLimitException) {
                tooLarge = true
            } catch (_: Exception) {
                // Exceptions may contain URLs or authentication state; never log them.
            } finally {
                connection?.disconnect()
                if (result == null) directory?.deleteRecursively()
            }
            complete(result, tooLarge)
        }
        return true
    }

    fun close() {
        pending?.cancel(true)
        executor.shutdownNow()
    }

    private fun prune() {
        val files = File(context.cacheDir, "downloads").listFiles().orEmpty().filter { it.isDirectory }.sortedBy { it.lastModified() }
        var size = files.sumOf { folder -> folder.listFiles().orEmpty().sumOf { it.length() } }
        val expiry = System.currentTimeMillis() - 24 * 60 * 60 * 1000L
        for (folder in files) {
            if (folder.lastModified() < expiry || size > 512L * 1024 * 1024) {
                val bytes = folder.listFiles().orEmpty().sumOf { it.length() }
                if (folder.deleteRecursively()) size -= bytes
            }
        }
    }

    private class SizeLimitException : IOException()
}
