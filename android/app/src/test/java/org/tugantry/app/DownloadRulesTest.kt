package org.tugantry.app

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DownloadRulesTest {
    @Test fun namesCannotEscapeDownloadDirectoryOrSpoofDirection() {
        assertEquals("report.pdf", DownloadRules.safeName("../../report.pdf"))
        assertEquals("report.pdf", DownloadRules.safeName("C:\\folder\\report.pdf"))
        assertEquals("_gpj.exe", DownloadRules.safeName("\u202egpj.exe"))
        assertEquals("TuGantry文件", DownloadRules.safeName(".."))
        assertEquals("a_b.pdf", DownloadRules.safeName("a\nb.pdf"))
    }

    @Test fun utf8DispositionAndMalformedParametersAreHandled() {
        assertEquals("报告+说明.pdf", DownloadRules.fileName("attachment; filename*=UTF-8''%E6%8A%A5%E5%91%8A+%E8%AF%B4%E6%98%8E.pdf", null))
        assertEquals("report.pdf", DownloadRules.fileName("attachment; filename*=UTF-8''%XX; filename=report.pdf", null))
        assertEquals("safe.zip", DownloadRules.fileName("attachment; filename=\"../../safe.zip\"", null))
    }

    @Test fun longChineseNamesStayWithinFilesystemByteLimits() {
        val name = DownloadRules.safeName("报告".repeat(100) + ".pdf")
        assertTrue(name.toByteArray(Charsets.UTF_8).size <= 240)
        assertTrue(name.isNotBlank())
    }

    @Test fun htmlWithMisleadingMimeStillUsesStaticPreview() {
        assertTrue(DownloadRules.isHtml("REPORT.HTML", "application/octet-stream"))
        assertTrue(DownloadRules.isHtml("report.txt", "text/html"))
        assertEquals("application/pdf", DownloadRules.mimeType("application/pdf; charset=UTF-8"))
        assertEquals("application/octet-stream", DownloadRules.mimeType("text/html\r\nX-Header: bad"))
    }
}
