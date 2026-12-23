package org.tugantry.app

import android.annotation.SuppressLint
import android.net.http.SslError
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.InetSocketAddress
import java.net.URI
import java.security.KeyStore
import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.Locale
import java.util.concurrent.atomic.AtomicReference
import javax.net.ssl.HostnameVerifier
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SNIHostName
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLHandshakeException
import javax.net.ssl.SSLPeerUnverifiedException
import javax.net.ssl.SSLSocket
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager

internal sealed class ProbeOutcome {
    data class Ready(
        val authMode: String,
        val detectedSsoOrigin: String = "",
    ) : ProbeOutcome()

    data class UntrustedCertificate(
        val sha256Hex: String,
        val subject: String,
    ) : ProbeOutcome()

    data object NetworkError : ProbeOutcome()
}

internal object TlsPinning {
    fun sha256Hex(certBytes: ByteArray): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(certBytes)
        return digest.joinToString("") { "%02x".format(Locale.ROOT, it) }
    }

    fun systemTrustManager(): X509TrustManager {
        val factory = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
        factory.init(null as KeyStore?)
        return factory.trustManagers.filterIsInstance<X509TrustManager>().first()
    }

    // Enforces user-confirmed leaf SHA-256 pinning and falls back to systemTm validation.
    @SuppressLint("CustomX509TrustManager")
    fun applyPinIfConfigured(connection: HttpURLConnection, profile: ServerProfile, targetUrl: String) {
        if (connection !is HttpsURLConnection || profile.pinnedCertSha256.isBlank()) return
        if (!NavigationPolicy.isWorkspace(profile, targetUrl)) return
        val expectedHost = NavigationPolicy.httpsUri(profile.serverOrigin)?.host ?: return
        val normalizedPin = ServerUrls.normalizeFingerprint(profile.pinnedCertSha256) ?: return
        val systemTm = systemTrustManager()
        val pinnedTm = object : X509TrustManager {
            override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) {
                throw CertificateException("client_auth_not_supported")
            }

            override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
                val leaf = chain?.firstOrNull() ?: throw CertificateException("missing_certificate")
                if (sha256Hex(leaf.encoded) == normalizedPin) return
                systemTm.checkServerTrusted(chain, authType)
            }

            override fun getAcceptedIssuers(): Array<X509Certificate> = systemTm.acceptedIssuers
        }
        val context = SSLContext.getInstance("TLS")
        context.init(null, arrayOf(pinnedTm), null)
        connection.sslSocketFactory = context.socketFactory
        val defaultVerifier = HttpsURLConnection.getDefaultHostnameVerifier()
        connection.hostnameVerifier = HostnameVerifier { hostname, session ->
            val leaf = session.peerCertificates.firstOrNull() as? X509Certificate
            val pinMatches = leaf != null &&
                hostname.equals(expectedHost, ignoreCase = true) &&
                sha256Hex(leaf.encoded) == normalizedPin
            pinMatches || defaultVerifier.verify(hostname, session)
        }
    }

    fun shouldProceedPinnedWebViewError(profile: ServerProfile?, error: SslError): Boolean {
        if (profile == null || profile.pinnedCertSha256.isBlank()) return false
        val primary = error.primaryError
        if (primary != SslError.SSL_UNTRUSTED && primary != SslError.SSL_IDMISMATCH) return false
        if (!NavigationPolicy.isWorkspace(profile, error.url)) return false
        val host = NavigationPolicy.httpsUri(error.url)?.host ?: return false
        val x509 = error.certificate?.x509Certificate
        val encoded = x509?.encoded ?: return false
        return profile.matchesPinnedCertificate(host, sha256Hex(encoded))
    }

    fun probeServer(serverOrigin: String, pinnedCertSha256: String): ProbeOutcome {
        val profile = ServerProfile(serverOrigin = serverOrigin, pinnedCertSha256 = pinnedCertSha256)
        val uri = NavigationPolicy.httpsUri(serverOrigin) ?: return ProbeOutcome.NetworkError
        val host = uri.host ?: return ProbeOutcome.NetworkError
        val port = if (uri.port == -1) 443 else uri.port
        return try {
            val modeUrl = "$serverOrigin/api/v1/auth/mode"
            val conn = (URI(modeUrl).toURL().openConnection() as HttpURLConnection).apply {
                instanceFollowRedirects = false
                connectTimeout = 10_000
                readTimeout = 10_000
                useCaches = false
                applyPinIfConfigured(this, profile, modeUrl)
            }
            try {
                if (conn.responseCode != HttpURLConnection.HTTP_OK) return ProbeOutcome.NetworkError
                val body = conn.inputStream.bufferedReader().use { it.readText() }
                val json = JSONObject(body)
                val mode = json.optString("mode", "").trim().lowercase(Locale.ROOT)
                if (mode.isEmpty()) return ProbeOutcome.NetworkError
                val detectedSso = if (mode == "oidc") {
                    detectExternalSsoOrigin(profile)
                } else ""
                ProbeOutcome.Ready(authMode = mode, detectedSsoOrigin = detectedSso)
            } finally {
                conn.disconnect()
            }
        } catch (_: SSLHandshakeException) {
            peekUntrustedCertificate(host, port)
        } catch (_: SSLPeerUnverifiedException) {
            peekUntrustedCertificate(host, port)
        } catch (_: Exception) {
            ProbeOutcome.NetworkError
        }
    }

    private fun detectExternalSsoOrigin(profile: ServerProfile): String {
        val loginUrl = "${profile.serverOrigin}/api/v1/auth/login"
        val conn = (URI(loginUrl).toURL().openConnection() as HttpURLConnection).apply {
            instanceFollowRedirects = false
            connectTimeout = 8_000
            readTimeout = 8_000
            useCaches = false
            applyPinIfConfigured(this, profile, loginUrl)
        }
        return try {
            val code = conn.responseCode
            if (code in 300..399) {
                val location = conn.getHeaderField("Location")
                val targetOrigin = ServerUrls.normalizeHttpsOrigin(location)
                if (targetOrigin != null && !NavigationPolicy.isWorkspace(profile, targetOrigin)) {
                    targetOrigin
                } else ""
            } else ""
        } catch (_: Exception) {
            ""
        } finally {
            conn.disconnect()
        }
    }

    // Captures the peer leaf for user confirmation while still validating through systemTm.
    @SuppressLint("CustomX509TrustManager")
    private fun peekUntrustedCertificate(host: String, port: Int): ProbeOutcome {
        val captured = AtomicReference<X509Certificate?>(null)
        val systemTm = systemTrustManager()
        val inspectingTm = object : X509TrustManager {
            override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) {
                throw CertificateException("client_auth_not_supported")
            }

            override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
                captured.compareAndSet(null, chain?.firstOrNull())
                systemTm.checkServerTrusted(chain, authType)
            }

            override fun getAcceptedIssuers(): Array<X509Certificate> = systemTm.acceptedIssuers
        }
        return try {
            val ctx = SSLContext.getInstance("TLS")
            ctx.init(null, arrayOf(inspectingTm), null)
            (ctx.socketFactory.createSocket() as SSLSocket).use { socket ->
                val bareHost = host.trim('[', ']')
                if (!bareHost.all { it.isDigit() || it == '.' } && ':' !in bareHost) {
                    val params = socket.sslParameters
                    params.serverNames = listOf(SNIHostName(bareHost))
                    socket.sslParameters = params
                }
                socket.soTimeout = 10_000
                socket.connect(InetSocketAddress(bareHost, port), 10_000)
                socket.startHandshake()
            }
            // Hostname mismatch cases can succeed trust check while failing hostname verification; inspect peer cert here.
            val leaf = captured.get()
            if (leaf != null) {
                ProbeOutcome.UntrustedCertificate(
                    sha256Hex = sha256Hex(leaf.encoded),
                    subject = leaf.subjectX500Principal?.name ?: host,
                )
            } else ProbeOutcome.NetworkError
        } catch (_: Exception) {
            val leaf = captured.get()
            if (leaf != null) {
                ProbeOutcome.UntrustedCertificate(
                    sha256Hex = sha256Hex(leaf.encoded),
                    subject = leaf.subjectX500Principal?.name ?: host,
                )
            } else ProbeOutcome.NetworkError
        }
    }
}
