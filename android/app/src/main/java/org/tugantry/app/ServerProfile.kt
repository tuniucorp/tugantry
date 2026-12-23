package org.tugantry.app

import java.net.URI
import java.util.Locale

internal data class ServerProfile(
    val serverOrigin: String,
    val ssoOrigin: String = "",
    val pinnedCertSha256: String = "",
) {
    val startUrl: String get() = "$serverOrigin/"

    fun matchesPinnedCertificate(host: String?, sha256Hex: String?): Boolean {
        if (pinnedCertSha256.isBlank() || host.isNullOrBlank() || sha256Hex.isNullOrBlank()) return false
        val expectedHost = NavigationPolicy.httpsUri(serverOrigin)?.host ?: return false
        return host.equals(expectedHost, ignoreCase = true) &&
            sha256Hex.lowercase(Locale.ROOT) == pinnedCertSha256.lowercase(Locale.ROOT)
    }
}

internal data class ConnectPrefill(
    val serverOrigin: String,
    val ssoOrigin: String = "",
)

internal object ServerUrls {
    private val hex64 = Regex("^[0-9a-f]{64}$")

    fun normalizeHttpsOrigin(raw: String?): String? {
        val nonNull = raw ?: return null
        if (nonNull.any { it == '\n' || it == '\r' || it == '\t' || it.isISOControl() }) return null
        val trimmed = nonNull.trim()
        if (trimmed.isEmpty() || trimmed.length > 512) return null
        if (trimmed.any { it.isWhitespace() } || '\\' in trimmed) return null
        val withScheme = when {
            "://" in trimmed -> trimmed
            ':' in trimmed && !trimmed.contains('.') && !trimmed.startsWith("[") -> return null
            Regex("^[a-zA-Z][a-zA-Z0-9+.-]*:.*").matches(trimmed) -> return null
            else -> "https://$trimmed"
        }
        val uri = try {
            URI(withScheme)
        } catch (_: Exception) {
            return null
        }
        if (!uri.scheme.equals("https", ignoreCase = true) || uri.isOpaque) return null
        if (uri.rawUserInfo != null || uri.host.isNullOrBlank()) return null
        val rawHost = uri.host!!
        if (rawHost.endsWith(".") || '%' in rawHost || '\\' in rawHost || '@' in rawHost) return null
        val port = uri.port
        if (port != -1 && (port < 1 || port > 65535)) return null
        val canonicalHost = rawHost.lowercase(Locale.ROOT)
        return if (port == -1 || port == 443) "https://$canonicalHost" else "https://$canonicalHost:$port"
    }

    fun normalizeFingerprint(raw: String?): String? {
        val cleaned = raw.orEmpty().replace(":", "").replace(" ", "").trim().lowercase(Locale.ROOT)
        return cleaned.takeIf { hex64.matches(it) }
    }

    fun formatFingerprint(hex: String): String =
        hex.uppercase(Locale.ROOT).chunked(2).joinToString(":")

    fun parseConnectDeepLink(raw: String?): ConnectPrefill? {
        val uri = try {
            raw?.let(::URI)
        } catch (_: Exception) {
            return null
        } ?: return null
        if (!uri.scheme.equals("tugantry", ignoreCase = true) || !uri.host.equals("connect", ignoreCase = true)) {
            return null
        }
        val params = parseQueryParams(uri.rawQuery)
        val server = normalizeHttpsOrigin(params["server"]) ?: return null
        val ssoRaw = params["sso"].orEmpty()
        val sso = if (ssoRaw.isBlank()) "" else (normalizeHttpsOrigin(ssoRaw) ?: return null)
        return ConnectPrefill(serverOrigin = server, ssoOrigin = if (sso == server) "" else sso)
    }

    private fun parseQueryParams(rawQuery: String?): Map<String, String> {
        if (rawQuery.isNullOrBlank()) return emptyMap()
        val result = linkedMapOf<String, String>()
        for (pair in rawQuery.split('&')) {
            if (pair.isEmpty()) continue
            val idx = pair.indexOf('=')
            val key = decodePart(if (idx >= 0) pair.substring(0, idx) else pair)
            val value = if (idx >= 0) decodePart(pair.substring(idx + 1)) else ""
            if (key.isNotEmpty() && key !in result) result[key] = value
        }
        return result
    }

    private fun decodePart(raw: String): String = try {
        java.net.URLDecoder.decode(raw, java.nio.charset.StandardCharsets.UTF_8.name())
    } catch (_: Exception) {
        ""
    }
}
