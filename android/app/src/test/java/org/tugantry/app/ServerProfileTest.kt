package org.tugantry.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ServerProfileTest {
    @Test fun normalizesHttpsOriginsAndBareHosts() {
        assertEquals("https://ai.example.com", ServerUrls.normalizeHttpsOrigin("https://ai.example.com/tasks"))
        assertEquals("https://ai.example.com", ServerUrls.normalizeHttpsOrigin("ai.example.com"))
        assertEquals("https://14.103.208.48", ServerUrls.normalizeHttpsOrigin("https://14.103.208.48:443/"))
        assertEquals("https://ai.example.com:8443", ServerUrls.normalizeHttpsOrigin("https://AI.Example.com:8443/path"))
    }

    @Test fun rejectsInsecureOrMalformedOrigins() {
        listOf(
            null,
            "",
            "http://ai.example.com",
            "javascript:alert(1)",
            "file:///etc/passwd",
            "https://user@ai.example.com",
            "https://ai.example.com./",
            "https://ai.example.com:99999",
            "https://ai.example.com\\@evil.test",
            "ai.example.com\n",
        ).forEach { raw ->
            assertNull("expected null for $raw", ServerUrls.normalizeHttpsOrigin(raw))
        }
    }

    @Test fun parsesConnectDeepLinksWithoutTrustingBadOrigins() {
        val parsed = ServerUrls.parseConnectDeepLink("tugantry://connect?server=https%3A%2F%2F14.103.208.48&sso=https%3A%2F%2Fsso.example.com")
        assertEquals(ConnectPrefill("https://14.103.208.48", "https://sso.example.com"), parsed)

        val sameOrigin = ServerUrls.parseConnectDeepLink("tugantry://connect?server=https%3A%2F%2Fai.example.com&sso=https%3A%2F%2Fai.example.com%2Fauth")
        assertEquals(ConnectPrefill("https://ai.example.com", ""), sameOrigin)

        assertNull(ServerUrls.parseConnectDeepLink("tugantry://connect?server=http%3A%2F%2Fai.example.com"))
        assertNull(ServerUrls.parseConnectDeepLink("https://evil.example.com/?server=https://ai.example.com"))
    }

    @Test fun certificatePinMatchesOnlyConfiguredHostAndExactFingerprint() {
        val hex = "a".repeat(64)
        val profile = ServerProfile(serverOrigin = "https://14.103.208.48", pinnedCertSha256 = hex)
        assertTrue(profile.matchesPinnedCertificate("14.103.208.48", hex.uppercase()))
        assertFalse(profile.matchesPinnedCertificate("14.103.208.49", hex))
        assertFalse(profile.matchesPinnedCertificate("14.103.208.48", "b".repeat(64)))
    }
}
