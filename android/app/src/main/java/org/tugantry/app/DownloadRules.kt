package org.tugantry.app

import java.net.URLDecoder
import java.nio.charset.StandardCharsets
import java.util.Locale

internal object DownloadRules {
    const val MAX_BYTES = 256L * 1024 * 1024

    fun safeName(candidate: String?): String {
        val cleaned = candidate.orEmpty().replace('\\', '/').substringAfterLast('/')
            .replace(Regex("[\\p{Cntrl}\\p{Cf}:*?\"<>|]"), "_").trim().trim('.')
            .take(120).trimEnd('.', ' ')
        val bounded = StringBuilder()
        var bytes = 0
        for (point in cleaned.codePoints().toArray()) {
            val character = String(Character.toChars(point))
            val length = character.toByteArray(StandardCharsets.UTF_8).size
            if (bytes + length > 240) break
            bounded.append(character)
            bytes += length
        }
        return bounded.toString().trimEnd('.', ' ').takeIf { it.isNotBlank() } ?: "TuGantry文件"
    }

    fun fileName(disposition: String?, fallback: String?): String {
        val header = disposition.orEmpty().take(4096)
        val extended = Regex("filename\\*\\s*=\\s*UTF-8''([^;]+)", RegexOption.IGNORE_CASE)
            .find(header)?.groupValues?.get(1)?.trim()?.trim('"')
        if (extended != null) {
            try {
                return safeName(URLDecoder.decode(extended.replace("+", "%2B"), StandardCharsets.UTF_8.name()))
            } catch (_: IllegalArgumentException) {
                // A malformed extended parameter must not bypass filename sanitization.
            }
        }
        val ordinary = Regex("filename\\s*=\\s*(?:\"([^\"]*)\"|([^;]*))", RegexOption.IGNORE_CASE)
            .find(header)?.groupValues?.let { it[1].ifEmpty { it[2] } }
        return safeName(ordinary ?: fallback)
    }

    fun mimeType(raw: String?): String = raw.orEmpty().substringBefore(';').trim()
        .lowercase(Locale.ROOT).takeIf { Regex("[a-z0-9.+-]+/[a-z0-9.+-]+").matches(it) }
        ?: "application/octet-stream"

    fun isHtml(name: String, mime: String): Boolean =
        mime == "text/html" || mime == "application/xhtml+xml" ||
            name.substringAfterLast('.', "").lowercase(Locale.ROOT) in setOf("html", "htm", "xhtml")
}
