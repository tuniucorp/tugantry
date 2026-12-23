package org.tugantry.app

import java.net.URI
import java.util.Locale

/** Native navigation is confined to the user-configured server origin and optional OIDC SSO origin. */
internal object NavigationPolicy {
    fun httpsUri(raw: String?): URI? = try {
        raw?.let(::URI)?.takeIf { uri ->
            uri.scheme.equals("https", ignoreCase = true) &&
                !uri.isOpaque &&
                uri.rawUserInfo == null &&
                !uri.host.isNullOrBlank() &&
                !uri.host!!.endsWith(".") &&
                '%' !in uri.host!! &&
                '\\' !in uri.host!! &&
                (uri.port == -1 || (uri.port in 1..65535))
        }
    } catch (_: Exception) {
        null
    }

    fun originKey(raw: String?): Pair<String, Int>? {
        val uri = httpsUri(raw) ?: return null
        val port = if (uri.port == -1) 443 else uri.port
        return uri.host!!.lowercase(Locale.ROOT) to port
    }

    fun allowsInApp(profile: ServerProfile?, raw: String?): Boolean {
        if (raw == "about:blank") return true
        if (profile == null) return false
        val target = originKey(raw) ?: return false
        val server = originKey(profile.serverOrigin) ?: return false
        if (target == server) return true
        val sso = profile.ssoOrigin.takeIf { it.isNotBlank() }?.let(::originKey)
        return sso != null && target == sso
    }

    fun isWorkspace(profile: ServerProfile?, raw: String?): Boolean {
        if (profile == null) return false
        val target = originKey(raw) ?: return false
        val server = originKey(profile.serverOrigin) ?: return false
        return target == server
    }

    private val generatedFilePath = Regex("/api/v1/files/(?:files/)?[^/]+/generated/.+")

    private fun isGeneratedFilePath(path: String): Boolean =
        !path.endsWith("/") && generatedFilePath.matches(path)

    fun isFileBrowser(profile: ServerProfile?, raw: String?): Boolean {
        val uri = httpsUri(raw) ?: return false
        return isWorkspace(profile, raw) && !isGeneratedFilePath(uri.path) && (
            uri.path == "/api/v1/files" ||
                uri.path == "/api/v1/files/" ||
                uri.path.startsWith("/api/v1/files/files/")
            )
    }

    fun allowsDownload(profile: ServerProfile?, raw: String?): Boolean {
        val uri = httpsUri(raw) ?: return false
        val path = uri.path ?: return false
        if (!isWorkspace(profile, raw) || uri.normalize().rawPath != uri.rawPath ||
            path.split('/').any { it == "." || it == ".." } || '\\' in path
        ) return false
        return isGeneratedFilePath(path) ||
            (path.startsWith("/api/v1/files/") && !isFileBrowser(profile, raw)) ||
            Regex("/api/v1/tasks/[^/]+/attachments/[^/]+").matches(path) ||
            Regex("/api/v1/tasks/[^/]+/charts/[^/]+").matches(path) ||
            Regex("/api/v1/(?:images|videos)/[^/]+/content").matches(path) ||
            Regex("/api/v1/skills/export/[^/]+").matches(path)
    }
}
