package org.tugantry.app

import android.content.Context
import androidx.core.content.edit

internal class ServerConfigStore(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences("tugantry_server", Context.MODE_PRIVATE)

    fun load(): ServerProfile? {
        val origin = ServerUrls.normalizeHttpsOrigin(prefs.getString("server_origin", null)) ?: return null
        val ssoRaw = prefs.getString("sso_origin", "").orEmpty()
        val sso = if (ssoRaw.isBlank()) "" else (ServerUrls.normalizeHttpsOrigin(ssoRaw) ?: "")
        val pin = ServerUrls.normalizeFingerprint(prefs.getString("pinned_cert_sha256", null)) ?: ""
        return ServerProfile(
            serverOrigin = origin,
            ssoOrigin = if (sso == origin) "" else sso,
            pinnedCertSha256 = pin,
        )
    }

    fun save(profile: ServerProfile) {
        val origin = ServerUrls.normalizeHttpsOrigin(profile.serverOrigin)
            ?: throw IllegalArgumentException("invalid_server_origin")
        val sso = if (profile.ssoOrigin.isBlank()) "" else {
            ServerUrls.normalizeHttpsOrigin(profile.ssoOrigin)
                ?: throw IllegalArgumentException("invalid_sso_origin")
        }
        val pin = if (profile.pinnedCertSha256.isBlank()) "" else {
            ServerUrls.normalizeFingerprint(profile.pinnedCertSha256)
                ?: throw IllegalArgumentException("invalid_pinned_cert")
        }
        prefs.edit {
            putString("server_origin", origin)
            putString("sso_origin", if (sso == origin) "" else sso)
            putString("pinned_cert_sha256", pin)
        }
    }

    fun clear() {
        prefs.edit { clear() }
    }
}
