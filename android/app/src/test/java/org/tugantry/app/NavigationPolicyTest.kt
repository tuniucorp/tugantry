package org.tugantry.app

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NavigationPolicyTest {
    private val domainProfile = ServerProfile(
        serverOrigin = "https://ai.example.com",
        ssoOrigin = "https://sso.example.com",
    )

    private val ipProfile = ServerProfile(
        serverOrigin = "https://14.103.208.48",
    )

    @Test fun configuredServerAndSsoOriginsAreAllowedInApp() {
        listOf(
            "https://ai.example.com/",
            "https://sso.example.com/realms/tugantry/",
            "https://AI.EXAMPLE.COM:443/tasks/x",
        ).forEach { assertTrue(it, NavigationPolicy.allowsInApp(domainProfile, it)) }

        assertTrue(NavigationPolicy.allowsInApp(ipProfile, "https://14.103.208.48/auth/realms/tugantry"))
        assertFalse(NavigationPolicy.allowsInApp(null, "https://ai.example.com/"))
    }

    @Test fun hostileAndUnconfiguredOriginsAreRejected() {
        listOf(
            null,
            "",
            "http://ai.example.com",
            "https://ai.example.com:444/",
            "https://user@ai.example.com/",
            "https://ai.example.com.evil.test/",
            "https://evil.ai.example.com/",
            "https://ai.example.com@evil.test/",
            "javascript:alert(1)",
            "file:///etc/passwd",
            "content://org.tugantry.app.files/downloads/a",
            "https://ai.example.com\\@evil.test/",
            "intent://ai.example.com",
            "https://ai.example.com./",
            "https://%61i.example.com/",
        ).forEach { assertFalse(it, NavigationPolicy.allowsInApp(domainProfile, it)) }
    }

    @Test fun downloadsNeverIncludeSsoOrOtherApis() {
        listOf(
            "https://sso.example.com/api/v1/files/api/raw/a",
            "https://evil.test/api/v1/files/api/raw/a",
            "https://ai.example.com/api/v1/auth/logout",
            "https://ai.example.com/api/v1/files/files/project/",
            "https://ai.example.com/api/v1/files/files/project/generated/",
            "https://ai.example.com/api/v1/files/files/project/generated/../secret.txt",
            "https://ai.example.com/api/v1/files/../auth/logout",
            "https://ai.example.com/api/v1/files/%2e%2e/auth/logout",
            "https://ai.example.com/api/v1/files/%5c../auth/logout",
            "blob:https://ai.example.com/id",
        ).forEach { assertFalse(it, NavigationPolicy.allowsDownload(domainProfile, it)) }
    }

    @Test fun protectedArtifactsAndFileBrowserHaveSeparateHandling() {
        listOf(
            "https://ai.example.com/api/v1/files/api/raw/project/report.pdf?inline=true",
            "https://ai.example.com/api/v1/files/files/project/generated/artifacts/id/report.pdf",
            "https://ai.example.com/api/v1/files/project/generated/artifacts/id/report.docx?downloadName=demo.docx",
            "https://ai.example.com/api/v1/tasks/task/attachments/attachment",
            "https://ai.example.com/api/v1/tasks/task/charts/chartid",
            "https://ai.example.com/api/v1/images/image/content",
            "https://ai.example.com/api/v1/skills/export/demo",
        ).forEach { assertTrue(it, NavigationPolicy.allowsDownload(domainProfile, it)) }
        assertTrue(NavigationPolicy.isFileBrowser(domainProfile, "https://ai.example.com/api/v1/files/files/project/"))
        assertFalse(NavigationPolicy.isFileBrowser(domainProfile, "https://ai.example.com/api/v1/files/files/project/generated/artifacts/id/report.pdf"))
        assertFalse(NavigationPolicy.isWorkspace(domainProfile, "https://sso.example.com/"))
    }
}
