package org.tugantry.app

internal object EngineSupport {
    // Matches the Next.js 16 browser support floor.
    fun supports(userAgent: String): Boolean {
        val major = Regex("(?:Chrome|Chromium)/(\\d+)").find(userAgent)?.groupValues?.get(1)?.toIntOrNull()
        return major != null && major >= 111
    }
}
